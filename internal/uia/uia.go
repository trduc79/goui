//go:build windows

// Package uia is a small raw COM client for Windows UI Automation.
//
// It exposes a background snapshot of a window's accessibility tree and
// element actions (invoke, select, set value, scroll, ...) without moving the
// mouse or taking the foreground, plus enough pattern support for app-specific
// adapters such as Slack.
package uia

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

const (
	ptrSize = 4 << (^uintptr(0) >> 63) // 4 or 8

	treeScopeElement     = 0x1
	treeScopeChildren    = 0x2
	treeScopeDescendants = 0x4
	treeScopeSubtree     = treeScopeElement | treeScopeChildren | treeScopeDescendants

	automationElementModeFull = 1
)

// Property IDs (UIAutomationClient.h).
const (
	propBoundingRectangle = 30001
	propControlType       = 30003
	propName              = 30005
	propIsEnabled         = 30010
	propAutomationID      = 30011
	propClassName         = 30012
	propHelpText          = 30013
	propIsOffscreen       = 30022
)

// Pattern IDs (UIAutomationClient.h).
const (
	PatternInvoke         = 10000
	PatternSelection      = 10001
	PatternValue          = 10002
	PatternScroll         = 10004
	PatternExpandCollapse = 10005
	PatternSelectionItem  = 10010
	PatternText           = 10014
	PatternToggle         = 10015
	PatternScrollItem     = 10017
)

// Control type IDs (UIAutomationClient.h).
const (
	TypeButton    = 50000
	TypeCheckBox  = 50002
	TypeComboBox  = 50003
	TypeEdit      = 50004
	TypeHyperlink = 50005
	TypeImage     = 50006
	TypeListItem  = 50007
	TypeList      = 50008
	TypeTabItem   = 50019
	TypeText      = 50020
	TypeToolBar   = 50021
	TypeTree      = 50023
	TypeTreeItem  = 50024
	TypeGroup     = 50026
	TypeDocument  = 50030
	TypeWindow    = 50032
	TypePane      = 50033
)

// ScrollAmount values for ScrollPattern.Scroll.
const (
	ScrollLargeDecrement = 0
	ScrollSmallDecrement = 1
	ScrollNoAmount       = 2
	ScrollLargeIncrement = 3
	ScrollSmallIncrement = 4
)

// Variant type values.
const (
	vtEmpty = 0
	vtI4    = 3
	vtR8    = 5
	vtBSTR  = 8
	vtBool  = 11
	vtArray = 0x2000
	vtByRef = 0x4000
)

var (
	ole32    = syscall.NewLazyDLL("ole32.dll")
	oleaut32 = syscall.NewLazyDLL("oleaut32.dll")

	procCoInitializeEx     = ole32.NewProc("CoInitializeEx")
	procCoUninitialize     = ole32.NewProc("CoUninitialize")
	procCoCreateInstance   = ole32.NewProc("CoCreateInstance")
	procVariantClear       = oleaut32.NewProc("VariantClear")
	procSysStringLen       = oleaut32.NewProc("SysStringLen")
	procSysAllocString     = oleaut32.NewProc("SysAllocString")
	procSysFreeString      = oleaut32.NewProc("SysFreeString")
	procSafeArrayGetLBound = oleaut32.NewProc("SafeArrayGetLBound")
	procSafeArrayGetUBound = oleaut32.NewProc("SafeArrayGetUBound")
	procSafeArrayAccess    = oleaut32.NewProc("SafeArrayAccessData")
	procSafeArrayUnaccess  = oleaut32.NewProc("SafeArrayUnaccessData")
)

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

func parseGUID(s string) guid {
	b, err := parseHexBytes(strings.ReplaceAll(s, "-", ""))
	if err != nil || len(b) != 16 {
		panic("bad guid " + s)
	}
	var g guid
	g.Data1 = uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	g.Data2 = uint16(b[4])<<8 | uint16(b[5])
	g.Data3 = uint16(b[6])<<8 | uint16(b[7])
	copy(g.Data4[:], b[8:16])
	return g
}

func parseHexBytes(s string) ([]byte, error) {
	if len(s)%2 != 0 {
		return nil, errors.New("odd hex length")
	}
	out := make([]byte, len(s)/2)
	for i := range out {
		hi := hexNibble(s[i*2])
		lo := hexNibble(s[i*2+1])
		if hi < 0 || lo < 0 {
			return nil, errors.New("bad hex")
		}
		out[i] = byte(hi<<4 | lo)
	}
	return out, nil
}

func hexNibble(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

var (
	clsidCUIAutomation = parseGUID("ff48dba4-60ef-4201-aa87-54103eef594e")
	iidIUIAutomation   = parseGUID("30cbe57d-d9d0-452a-ab13-7ac5ac4825ee")
)

// Rect is a screen rectangle in physical pixels.
type Rect struct {
	X      int32
	Y      int32
	Width  int32
	Height int32
}

// Element is a plain-data snapshot of one UI Automation element.
type Element struct {
	ControlType  int32
	Type         string
	Name         string
	ClassName    string
	AutomationID string
	HelpText     string
	Rect         Rect
	Offscreen    bool
	Disabled     bool
}

// Snapshot is a point-in-time view of a window's raw accessibility tree.
// Token identifies the cached COM element array used by the action methods.
type Snapshot struct {
	Token    int64
	HWND     uintptr
	Elements []Element
}

func hrFailed(hr uintptr) bool { return int32(hr) < 0 }

func comRelease(obj uintptr) {
	if obj != 0 {
		comCall(obj, 2)
	}
}

func comCall(obj uintptr, method int, args ...uintptr) uintptr {
	if obj == 0 {
		return 0x80004003 // E_POINTER
	}
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + uintptr(method)*ptrSize))
	all := make([]uintptr, 0, len(args)+1)
	all = append(all, obj)
	all = append(all, args...)
	r1, _, _ := syscall.SyscallN(fn, all...)
	return r1
}

// Client serializes UIA COM calls on a single COM-initialized thread.
type Client struct {
	ch chan func(*worker)
}

type worker struct {
	automation uintptr
	trueCond   uintptr
	cacheReq   uintptr
	rawWalker  uintptr

	nextToken int64
	snapElems []uintptr
	snapToken int64
	snapHWND  uintptr
}

// NewClient creates a UI Automation client with its own COM worker thread.
func NewClient() *Client {
	c := &Client{ch: make(chan func(*worker))}
	w := &worker{}
	ready := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		// Stay locked to this OS thread for the lifetime of the worker;
		// intentionally no UnlockOSThread.
		if err := w.init(); err != nil {
			ready <- err
			return
		}
		ready <- nil
		for fn := range c.ch {
			fn(w)
		}
	}()
	if err := <-ready; err != nil {
		panic("uia: " + err.Error())
	}
	return c
}

func (w *worker) init() error {
	hr, _, _ := procCoInitializeEx.Call(0, 0x0) // COINIT_MULTITHREADED
	if hrFailed(hr) && int32(hr) != 1 {         // S_FALSE is fine
		return fmt.Errorf("CoInitializeEx: %#x", uint32(hr))
	}
	var auto uintptr
	hr, _, _ = procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidCUIAutomation)), 0, 1, /*CLSCTX_INPROC_SERVER*/
		uintptr(unsafe.Pointer(&iidIUIAutomation)), uintptr(unsafe.Pointer(&auto)))
	runtime.KeepAlive(&clsidCUIAutomation)
	runtime.KeepAlive(&iidIUIAutomation)
	if hrFailed(hr) || auto == 0 {
		return fmt.Errorf("CoCreateInstance(CUIAutomation): %#x", uint32(hr))
	}
	w.automation = auto

	var cond uintptr
	hr = comCall(w.automation, 21, uintptr(unsafe.Pointer(&cond))) // CreateTrueCondition
	if hrFailed(hr) || cond == 0 {
		return fmt.Errorf("CreateTrueCondition: %#x", uint32(hr))
	}
	w.trueCond = cond

	var req uintptr
	hr = comCall(w.automation, 20, uintptr(unsafe.Pointer(&req))) // CreateCacheRequest
	if hrFailed(hr) || req == 0 {
		return fmt.Errorf("CreateCacheRequest: %#x", uint32(hr))
	}
	for _, p := range []int32{
		propBoundingRectangle, propControlType, propName, propIsEnabled,
		propAutomationID, propClassName, propHelpText, propIsOffscreen,
	} {
		hr = comCall(req, 3, uintptr(p)) // AddProperty
		if hrFailed(hr) {
			return fmt.Errorf("CacheRequest.AddProperty(%d): %#x", p, uint32(hr))
		}
	}
	hr = comCall(req, 7, treeScopeSubtree) // put_TreeScope
	if hrFailed(hr) {
		return fmt.Errorf("CacheRequest.put_TreeScope: %#x", uint32(hr))
	}
	hr = comCall(req, 11, automationElementModeFull) // put_AutomationElementMode
	if hrFailed(hr) {
		return fmt.Errorf("CacheRequest.put_AutomationElementMode: %#x", uint32(hr))
	}
	w.cacheReq = req

	var walker uintptr
	hr = comCall(w.automation, 16, uintptr(unsafe.Pointer(&walker))) // get_RawViewWalker
	if hrFailed(hr) || walker == 0 {
		return fmt.Errorf("get_RawViewWalker: %#x", uint32(hr))
	}
	w.rawWalker = walker
	return nil
}

func (c *Client) run(fn func(w *worker)) {
	done := make(chan struct{})
	c.ch <- func(w *worker) {
		fn(w)
		close(done)
	}
	<-done
}

// Snapshot captures the raw accessibility tree of hwnd.
func (c *Client) Snapshot(hwnd uintptr) (Snapshot, error) {
	var snap Snapshot
	var err error
	c.run(func(w *worker) { snap, err = w.snapshot(hwnd) })
	return snap, err
}

func (w *worker) snapshot(hwnd uintptr) (Snapshot, error) {
	for _, el := range w.snapElems {
		comRelease(el)
	}
	w.snapElems = nil
	var root uintptr
	hr := comCall(w.automation, 6, hwnd, uintptr(unsafe.Pointer(&root))) // ElementFromHandle
	runtime.KeepAlive(&root)
	if hrFailed(hr) || root == 0 {
		return Snapshot{}, fmt.Errorf("ElementFromHandle(%#x) failed: %#x", hwnd, uint32(hr))
	}
	defer comRelease(root)

	var arr uintptr
	hr = comCall(root, 8, treeScopeSubtree, w.trueCond, w.cacheReq, uintptr(unsafe.Pointer(&arr))) // FindAllBuildCache
	runtime.KeepAlive(&arr)
	if hrFailed(hr) || arr == 0 {
		return Snapshot{}, fmt.Errorf("FindAllBuildCache failed: %#x", uint32(hr))
	}
	defer comRelease(arr)

	var length int32
	hr = comCall(arr, 3, uintptr(unsafe.Pointer(&length))) // get_Length
	runtime.KeepAlive(&length)
	if hrFailed(hr) {
		return Snapshot{}, fmt.Errorf("element array length failed: %#x", uint32(hr))
	}
	count := int(length)
	elems := make([]Element, 0, count)
	ptrs := make([]uintptr, 0, count)
	for i := 0; i < count; i++ {
		var el uintptr
		hr = comCall(arr, 4, uintptr(i), uintptr(unsafe.Pointer(&el))) // GetElement
		runtime.KeepAlive(&el)
		if hrFailed(hr) || el == 0 {
			continue
		}
		e, eerr := readCachedElement(el)
		if eerr != nil {
			comRelease(el)
			continue
		}
		// The control view omits raw-only text (e.g. Slack channel names);
		// RawDescendants can inspect a specific element's raw subtree.
		elems = append(elems, e)
		ptrs = append(ptrs, el)
	}
	w.snapElems = ptrs
	w.nextToken++
	w.snapToken = w.nextToken
	w.snapHWND = hwnd
	return Snapshot{Token: w.snapToken, HWND: hwnd, Elements: elems}, nil
}

func readCachedElement(el uintptr) (Element, error) {
	var e Element
	var err error
	if e.ControlType, err = cachedI4(el, propControlType); err != nil {
		return e, err
	}
	e.Type = controlTypeName(e.ControlType)
	e.Name = cachedString(el, propName)
	e.ClassName = cachedString(el, propClassName)
	e.AutomationID = cachedString(el, propAutomationID)
	e.HelpText = cachedString(el, propHelpText)
	if b, ok := cachedBool(el, propIsEnabled); ok {
		e.Disabled = !b
	}
	if b, ok := cachedBool(el, propIsOffscreen); ok {
		e.Offscreen = b
	}
	e.Rect = cachedRect(el, propBoundingRectangle)
	return e, nil
}

// variant is 24 bytes on x64 and 16 bytes on x86. The payload starts at byte
// offset 8 on both architectures.
type variant struct {
	buf [8 + 2*ptrSize]byte
}

func (v *variant) vt() uint16 { return *(*uint16)(unsafe.Pointer(&v.buf[0])) }
func (v *variant) payload() unsafe.Pointer {
	return unsafe.Pointer(&v.buf[8])
}
func (v *variant) clear() {
	procVariantClear.Call(uintptr(unsafe.Pointer(&v.buf[0])))
	runtime.KeepAlive(v)
}

func getCachedVariant(el uintptr, propID int32) (variant, bool) {
	var v variant
	hr := comCall(el, 12, uintptr(propID), uintptr(unsafe.Pointer(&v.buf[0]))) // GetCachedPropertyValue
	runtime.KeepAlive(&v)
	return v, !hrFailed(hr)
}

func cachedI4(el uintptr, propID int32) (int32, error) {
	v, ok := getCachedVariant(el, propID)
	if !ok {
		return 0, fmt.Errorf("property %d unavailable", propID)
	}
	defer v.clear()
	vt := v.vt()
	if vt == vtEmpty {
		return 0, nil
	}
	if vt != vtI4 && vt != 22 /*VT_INT*/ {
		if vt == vtR8 {
			return int32(math.Round(*(*float64)(v.payload()))), nil
		}
		return 0, nil
	}
	return *(*int32)(v.payload()), nil
}

func cachedBool(el uintptr, propID int32) (bool, bool) {
	v, ok := getCachedVariant(el, propID)
	if !ok {
		return false, false
	}
	defer v.clear()
	switch v.vt() {
	case vtBool:
		return *(*int16)(v.payload()) != 0, true
	case vtI4:
		return *(*int32)(v.payload()) != 0, true
	case vtEmpty:
		return false, true
	}
	return false, false
}

func cachedString(el uintptr, propID int32) string {
	v, ok := getCachedVariant(el, propID)
	if !ok {
		return ""
	}
	defer v.clear()
	if v.vt() != vtBSTR {
		return ""
	}
	bstr := *(*uintptr)(v.payload())
	if bstr == 0 {
		return ""
	}
	n, _, _ := procSysStringLen.Call(bstr)
	if n == 0 {
		return ""
	}
	u16 := unsafe.Slice((*uint16)(unsafe.Pointer(bstr)), int(n))
	s := syscall.UTF16ToString(u16)
	runtime.KeepAlive(u16)
	return s
}

func cachedRect(el uintptr, propID int32) Rect {
	v, ok := getCachedVariant(el, propID)
	if !ok {
		return Rect{}
	}
	defer v.clear()
	vt := v.vt()
	if vt&vtArray == 0 || vt&0xfff != vtR8 {
		return Rect{}
	}
	sa := *(*uintptr)(v.payload())
	if sa == 0 {
		return Rect{}
	}
	var lb, ub int32
	if hr, _, _ := procSafeArrayGetLBound.Call(sa, 1, uintptr(unsafe.Pointer(&lb))); hrFailed(hr) {
		return Rect{}
	}
	if hr, _, _ := procSafeArrayGetUBound.Call(sa, 1, uintptr(unsafe.Pointer(&ub))); hrFailed(hr) {
		return Rect{}
	}
	if ub-lb+1 < 4 {
		return Rect{}
	}
	var data uintptr
	if hr, _, _ := procSafeArrayAccess.Call(sa, uintptr(unsafe.Pointer(&data))); hrFailed(hr) || data == 0 {
		return Rect{}
	}
	vals := unsafe.Slice((*float64)(unsafe.Pointer(data)), 4)
	toI32 := func(f float64) int32 {
		if math.IsNaN(f) || math.IsInf(f, 0) || f > math.MaxInt32 || f < math.MinInt32 {
			return 0
		}
		return int32(math.Round(f))
	}
	r := Rect{
		X:      toI32(vals[0]),
		Y:      toI32(vals[1]),
		Width:  toI32(vals[2]),
		Height: toI32(vals[3]),
	}
	procSafeArrayUnaccess.Call(sa, data)
	runtime.KeepAlive(vals)
	return r
}

func controlTypeName(id int32) string {
	switch id {
	case TypeButton:
		return "button"
	case TypeCheckBox:
		return "checkbox"
	case TypeComboBox:
		return "combobox"
	case TypeEdit:
		return "edit"
	case TypeHyperlink:
		return "hyperlink"
	case TypeImage:
		return "image"
	case TypeListItem:
		return "listitem"
	case TypeList:
		return "list"
	case TypeTabItem:
		return "tabitem"
	case TypeText:
		return "text"
	case TypeToolBar:
		return "toolbar"
	case TypeTree:
		return "tree"
	case TypeTreeItem:
		return "treeitem"
	case TypeGroup:
		return "group"
	case TypeDocument:
		return "document"
	case TypeWindow:
		return "window"
	case TypePane:
		return "pane"
	}
	return fmt.Sprintf("control(%d)", id)
}

// elementAt returns a referenced IUIAutomationElement for snapshot index.
func (w *worker) elementAt(token int64, index int) (uintptr, error) {
	if token != w.snapToken || len(w.snapElems) == 0 {
		return 0, errors.New("stale or unknown snapshot token; take a new snapshot")
	}
	if index < 0 || index >= len(w.snapElems) {
		return 0, fmt.Errorf("element %d out of range (snapshot has %d elements)", index, len(w.snapElems))
	}
	el := w.snapElems[index]
	comCall(el, 1) // AddRef; runAction releases
	return el, nil
}

func (w *worker) runAction(token int64, index int, fn func(el uintptr) error) error {
	el, err := w.elementAt(token, index)
	if err != nil {
		return err
	}
	defer comRelease(el)
	return fn(el)
}

func getPattern(el uintptr, patternID int32) (uintptr, error) {
	var pat uintptr
	hr := comCall(el, 16, uintptr(patternID), uintptr(unsafe.Pointer(&pat))) // GetCurrentPattern
	runtime.KeepAlive(&pat)
	if hrFailed(hr) || pat == 0 {
		return 0, fmt.Errorf("pattern %d not supported (%#x)", patternID, uint32(hr))
	}
	return pat, nil
}

// Invoke performs InvokePattern.Invoke on snapshot element index.
func (c *Client) Invoke(token int64, index int) error {
	var err error
	c.run(func(w *worker) {
		err = w.runAction(token, index, func(el uintptr) error {
			pat, perr := getPattern(el, PatternInvoke)
			if perr != nil {
				return perr
			}
			defer comRelease(pat)
			if hr := comCall(pat, 3); hrFailed(hr) {
				return fmt.Errorf("Invoke failed: %#x", uint32(hr))
			}
			return nil
		})
	})
	return err
}

// SetFocus gives snapshot element index keyboard focus inside its window
// (IUIAutomationElement::SetFocus). It does not bring the window to the front.
func (c *Client) SetFocus(token int64, index int) error {
	var err error
	c.run(func(w *worker) {
		err = w.runAction(token, index, func(el uintptr) error {
			if hr := comCall(el, 3); hrFailed(hr) {
				return fmt.Errorf("SetFocus failed: %#x", uint32(hr))
			}
			return nil
		})
	})
	return err
}

// HasKeyboardFocus reports, live, whether snapshot element index holds keyboard
// focus (IUIAutomationElement::CurrentHasKeyboardFocus).
func (c *Client) HasKeyboardFocus(token int64, index int) bool {
	has := false
	c.run(func(w *worker) {
		_ = w.runAction(token, index, func(el uintptr) error {
			var v int32
			if hr := comCall(el, 26, uintptr(unsafe.Pointer(&v))); !hrFailed(hr) {
				has = v != 0
			}
			runtime.KeepAlive(&v)
			return nil
		})
	})
	return has
}

// Select performs SelectionItemPattern.Select.
func (c *Client) Select(token int64, index int) error {
	var err error
	c.run(func(w *worker) {
		err = w.runAction(token, index, func(el uintptr) error {
			pat, perr := getPattern(el, PatternSelectionItem)
			if perr != nil {
				return perr
			}
			defer comRelease(pat)
			if hr := comCall(pat, 3); hrFailed(hr) {
				return fmt.Errorf("Select failed: %#x", uint32(hr))
			}
			return nil
		})
	})
	return err
}

// IsSelected reports the SelectionItemPattern selected state.
func (c *Client) IsSelected(token int64, index int) bool {
	selected := false
	c.run(func(w *worker) {
		_ = w.runAction(token, index, func(el uintptr) error {
			pat, err := getPattern(el, PatternSelectionItem)
			if err != nil {
				return err
			}
			defer comRelease(pat)
			var v int32
			if hr := comCall(pat, 6, uintptr(unsafe.Pointer(&v))); !hrFailed(hr) {
				selected = v != 0
			}
			runtime.KeepAlive(&v)
			return nil
		})
	})
	return selected
}

// Toggle performs TogglePattern.Toggle.
func (c *Client) Toggle(token int64, index int) error {
	var err error
	c.run(func(w *worker) {
		err = w.runAction(token, index, func(el uintptr) error {
			pat, perr := getPattern(el, PatternToggle)
			if perr != nil {
				return perr
			}
			defer comRelease(pat)
			if hr := comCall(pat, 3); hrFailed(hr) {
				return fmt.Errorf("Toggle failed: %#x", uint32(hr))
			}
			return nil
		})
	})
	return err
}

// ToggleState returns TogglePattern state: 0 off, 1 on, 2 indeterminate.
func (c *Client) ToggleState(token int64, index int) (int, error) {
	state := -1
	var err error
	c.run(func(w *worker) {
		err = w.runAction(token, index, func(el uintptr) error {
			pat, perr := getPattern(el, PatternToggle)
			if perr != nil {
				return perr
			}
			defer comRelease(pat)
			var v int32
			if hr := comCall(pat, 4, uintptr(unsafe.Pointer(&v))); hrFailed(hr) {
				return fmt.Errorf("ToggleState failed: %#x", uint32(hr))
			}
			runtime.KeepAlive(&v)
			state = int(v)
			return nil
		})
	})
	return state, err
}

// Expand or Collapse use ExpandCollapsePattern.
func (c *Client) Expand(token int64, index int, expand bool) error {
	var err error
	c.run(func(w *worker) {
		err = w.runAction(token, index, func(el uintptr) error {
			pat, perr := getPattern(el, PatternExpandCollapse)
			if perr != nil {
				return perr
			}
			defer comRelease(pat)
			method := 3
			if !expand {
				method = 4
			}
			if hr := comCall(pat, method); hrFailed(hr) {
				return fmt.Errorf("ExpandCollapse failed: %#x", uint32(hr))
			}
			return nil
		})
	})
	return err
}

// ExpandState returns the ExpandCollapsePattern state of a snapshot element:
// 0 collapsed, 1 expanded, 2 partially expanded, 3 leaf node.
func (c *Client) ExpandState(token int64, index int) (int, error) {
	state := -1
	var err error
	c.run(func(w *worker) {
		err = w.runAction(token, index, func(el uintptr) error {
			pat, perr := getPattern(el, PatternExpandCollapse)
			if perr != nil {
				return perr
			}
			defer comRelease(pat)
			var v int32
			if hr := comCall(pat, 5, uintptr(unsafe.Pointer(&v))); hrFailed(hr) {
				return fmt.Errorf("ExpandCollapseState failed: %#x", uint32(hr))
			}
			runtime.KeepAlive(&v)
			state = int(v)
			return nil
		})
	})
	return state, err
}

// ScrollIntoView performs ScrollItemPattern.ScrollIntoView.
func (c *Client) ScrollIntoView(token int64, index int) error {
	var err error
	c.run(func(w *worker) {
		err = w.runAction(token, index, func(el uintptr) error {
			pat, perr := getPattern(el, PatternScrollItem)
			if perr != nil {
				return perr
			}
			defer comRelease(pat)
			if hr := comCall(pat, 3); hrFailed(hr) {
				return fmt.Errorf("ScrollIntoView failed: %#x", uint32(hr))
			}
			return nil
		})
	})
	return err
}

// SetValue performs ValuePattern.SetValue.
func (c *Client) SetValue(token int64, index int, value string) error {
	var err error
	c.run(func(w *worker) {
		err = w.runAction(token, index, func(el uintptr) error {
			pat, perr := getPattern(el, PatternValue)
			if perr != nil {
				return perr
			}
			defer comRelease(pat)
			u16, cerr := syscall.UTF16PtrFromString(value)
			if cerr != nil {
				return cerr
			}
			bstr, _, _ := procSysAllocString.Call(uintptr(unsafe.Pointer(u16)))
			if bstr == 0 {
				return errors.New("SysAllocString failed")
			}
			hr := comCall(pat, 3, bstr)
			procSysFreeString.Call(bstr)
			runtime.KeepAlive(u16)
			if hrFailed(hr) {
				return fmt.Errorf("SetValue failed: %#x", uint32(hr))
			}
			return nil
		})
	})
	return err
}

// Scroll performs ScrollPattern.Scroll with the given scroll amounts.
func (c *Client) Scroll(token int64, index int, horizontal, vertical int) error {
	var err error
	c.run(func(w *worker) {
		err = w.runAction(token, index, func(el uintptr) error {
			pat, perr := getPattern(el, PatternScroll)
			if perr != nil {
				return perr
			}
			defer comRelease(pat)
			hr := comCall(pat, 3, uintptr(horizontal), uintptr(vertical))
			if hrFailed(hr) {
				return fmt.Errorf("Scroll failed: %#x", uint32(hr))
			}
			return nil
		})
	})
	return err
}

// ScrollInfo describes a scrollable element's current vertical state.
type ScrollInfo struct {
	VerticallyScrollable   bool
	HorizontallyScrollable bool
	VerticalPercent        float64
	HorizontalPercent      float64
	VerticalViewSize       float64
}

// GetScrollInfo queries ScrollPattern on snapshot element index.
func (c *Client) GetScrollInfo(token int64, index int) (ScrollInfo, error) {
	var info ScrollInfo
	var err error
	c.run(func(w *worker) {
		err = w.runAction(token, index, func(el uintptr) error {
			pat, perr := getPattern(el, PatternScroll)
			if perr != nil {
				return perr
			}
			defer comRelease(pat)
			info.VerticallyScrollable = patternBool(pat, 10)
			info.HorizontallyScrollable = patternBool(pat, 9)
			info.VerticalPercent = patternDouble(pat, 6)
			info.HorizontalPercent = patternDouble(pat, 5)
			info.VerticalViewSize = patternDouble(pat, 8)
			return nil
		})
	})
	return info, err
}

func patternBool(pat uintptr, method int) bool {
	var v int32
	hr := comCall(pat, method, uintptr(unsafe.Pointer(&v)))
	runtime.KeepAlive(&v)
	return !hrFailed(hr) && v != 0
}

func patternDouble(pat uintptr, method int) float64 {
	var v float64
	hr := comCall(pat, method, uintptr(unsafe.Pointer(&v)))
	runtime.KeepAlive(&v)
	if hrFailed(hr) {
		return 0
	}
	return v
}

// Value returns ValuePattern.CurrentValue for a snapshot element.
func (c *Client) Value(token int64, index int) (string, error) {
	var out string
	var err error
	c.run(func(w *worker) {
		err = w.runAction(token, index, func(el uintptr) error {
			pat, perr := getPattern(el, PatternValue)
			if perr != nil {
				return perr
			}
			defer comRelease(pat)
			var bstr uintptr
			hr := comCall(pat, 4, uintptr(unsafe.Pointer(&bstr)))
			runtime.KeepAlive(&bstr)
			if hrFailed(hr) {
				return fmt.Errorf("Value failed: %#x", uint32(hr))
			}
			if bstr == 0 {
				return nil
			}
			n, _, _ := procSysStringLen.Call(bstr)
			if n > 0 {
				out = syscall.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Pointer(bstr)), int(n)))
			}
			procSysFreeString.Call(bstr)
			return nil
		})
	})
	return out, err
}

// Text returns the full text exposed by a UI Automation TextPattern element.
func (c *Client) Text(token int64, index int) (string, error) {
	return c.TextMax(token, index, -1)
}

// TextMax is Text with a maximum number of characters (max <= 0 means all).
// Passing a bound keeps a large document from being copied into memory when
// only the start is needed.
func (c *Client) TextMax(token int64, index int, max int) (string, error) {
	var out string
	var err error
	c.run(func(w *worker) {
		err = w.runAction(token, index, func(el uintptr) error {
			pat, perr := getPattern(el, PatternText)
			if perr != nil {
				return perr
			}
			defer comRelease(pat)

			var rangePtr uintptr
			// IUIAutomationTextPattern::get_DocumentRange (after RangeFromPoint,
			// RangeFromChild, GetSelection and GetVisibleRanges).
			hr := comCall(pat, 7, uintptr(unsafe.Pointer(&rangePtr)))
			runtime.KeepAlive(&rangePtr)
			if hrFailed(hr) || rangePtr == 0 {
				return fmt.Errorf("TextPattern document range failed: %#x", uint32(hr))
			}
			defer comRelease(rangePtr)

			maxLength := uintptr(0xFFFFFFFF) // -1: the whole range
			if max > 0 {
				maxLength = uintptr(max)
			}
			var bstr uintptr
			// IUIAutomationTextRange::GetText(int maxLength, BSTR *text).
			hr = comCall(rangePtr, 12, maxLength, uintptr(unsafe.Pointer(&bstr)))
			runtime.KeepAlive(&bstr)
			if hrFailed(hr) {
				return fmt.Errorf("TextRange GetText failed: %#x", uint32(hr))
			}
			if bstr != 0 {
				n, _, _ := procSysStringLen.Call(bstr)
				if n > 0 {
					out = syscall.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Pointer(bstr)), int(n)))
				}
				procSysFreeString.Call(bstr)
			}
			return nil
		})
	})
	return out, err
}

// HasPattern reports whether a snapshot element currently supports patternID.
func (c *Client) HasPattern(token int64, index int, patternID int32) bool {
	ok := false
	c.run(func(w *worker) {
		_ = w.runAction(token, index, func(el uintptr) error {
			pat, err := getPattern(el, patternID)
			if err == nil {
				ok = true
				comRelease(pat)
			}
			return nil
		})
	})
	return ok
}

// RawDescendants inspects the raw-only subtree below snapshot element index
// (up to max nodes). Chromium puts some text, such as Slack sidebar channel
// names, in raw elements excluded from the control-view snapshot.
func (c *Client) RawDescendants(token int64, index int, max int) ([]Element, error) {
	var out []Element
	var err error
	c.run(func(w *worker) {
		if max <= 0 {
			max = 16
		}
		start, aerr := w.elementAt(token, index)
		if aerr != nil {
			err = aerr
			return
		}
		defer comRelease(start)
		var first uintptr
		hr := comCall(w.rawWalker, 10, start, w.cacheReq, uintptr(unsafe.Pointer(&first))) // GetFirstChildElementBuildCache
		runtime.KeepAlive(&first)
		if hrFailed(hr) || first == 0 {
			return
		}
		stack := []uintptr{first}
		for len(stack) > 0 && len(out) < max {
			el := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			e, eerr := readCachedElement(el)
			var child, next uintptr
			hrChild := comCall(w.rawWalker, 10, el, w.cacheReq, uintptr(unsafe.Pointer(&child)))
			runtime.KeepAlive(&child)
			hrNext := comCall(w.rawWalker, 12, el, w.cacheReq, uintptr(unsafe.Pointer(&next)))
			runtime.KeepAlive(&next)
			comRelease(el)
			if eerr == nil {
				out = append(out, e)
			}
			if !hrFailed(hrNext) && next != 0 {
				stack = append(stack, next)
			}
			if !hrFailed(hrChild) && child != 0 {
				stack = append(stack, child)
			}
		}
		for _, el := range stack {
			comRelease(el)
		}
	})
	return out, err
}

// Close releases snapshot resources on the worker thread.
func (c *Client) Close() {
	if c == nil {
		return
	}
	c.run(func(w *worker) {
		for _, el := range w.snapElems {
			comRelease(el)
		}
		w.snapElems = nil
	})
}
