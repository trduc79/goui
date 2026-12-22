package radar

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
)

// Power BI report definitions (docs/plan-radar.md 6.13): an exported report
// JSON lists its pages and visuals, and each visual's fields reference the
// model's columns and measures. Parsing it needs no credentials; getting the
// file is the deployment question (one of the R0 open questions).

// ReportField is one field a visual shows.
type ReportField struct {
	Page   string `json:"page"`
	Visual string `json:"visual"`
	Ref    string `json:"ref"`
}

// reportDef is the part of the report JSON the map needs.
type reportDef struct {
	Name     string `json:"name"`
	Sections []struct {
		Name             string `json:"name"`
		DisplayName      string `json:"displayName"`
		VisualContainers []struct {
			Config json.RawMessage `json:"config"`
		} `json:"visualContainers"`
	} `json:"sections"`
}

// ParseReportDef reads a report definition into its fields. A visual whose
// config does not parse is skipped, not fatal: one broken visual must not cost
// the whole report.
func ParseReportDef(data []byte) ([]ReportField, error) {
	var def reportDef
	if err := json.Unmarshal(data, &def); err != nil {
		return nil, fmt.Errorf("report definition: %w", err)
	}
	var out []ReportField
	for _, sec := range def.Sections {
		page := sec.DisplayName
		if page == "" {
			page = sec.Name
		}
		for vi, vc := range sec.VisualContainers {
			cfg := []byte(vc.Config)
			if len(cfg) == 0 {
				continue
			}
			// The config is often a JSON string that holds the JSON.
			var asString string
			if cfg[0] == '"' && json.Unmarshal(cfg, &asString) == nil {
				cfg = []byte(asString)
			}
			var anyCfg any
			if err := json.Unmarshal(cfg, &anyCfg); err != nil {
				continue
			}
			visual := visualName(anyCfg, vi)
			for _, ref := range queryRefs(cfg) {
				out = append(out, ReportField{Page: page, Visual: visual, Ref: ref})
			}
		}
	}
	return out, nil
}

// visualName is the config's own name, or the type and index, or the index.
func visualName(cfg any, i int) string {
	if m, ok := cfg.(map[string]any); ok {
		if s, ok := m["name"].(string); ok && s != "" {
			return s
		}
		if sv, ok := m["singleVisual"].(map[string]any); ok {
			if s, ok := sv["visualType"].(string); ok && s != "" {
				return fmt.Sprintf("%s-%d", s, i)
			}
		}
	}
	return fmt.Sprintf("visual-%d", i)
}

// queryRefs is every queryRef in a config, in document order. It streams the
// JSON tokens rather than walking a decoded map, whose iteration order is
// random and would make the field order differ from run to run.
func queryRefs(cfg []byte) []string {
	dec := json.NewDecoder(bytes.NewReader(cfg))
	var out []string
	walkRefs(dec, &out)
	return out
}

// walkRefs consumes one JSON value from dec and appends its queryRefs.
func walkRefs(dec *json.Decoder, out *[]string) {
	tok, err := dec.Token()
	if err != nil {
		return
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return
	}
	switch d {
	case '{':
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return
			}
			if kt == "queryRef" {
				var raw json.RawMessage
				if err := dec.Decode(&raw); err != nil {
					return
				}
				var s string
				if json.Unmarshal(raw, &s) == nil && s != "" {
					*out = append(*out, s)
				} else {
					walkRefs(json.NewDecoder(bytes.NewReader(raw)), out)
				}
				continue
			}
			walkRefs(dec, out)
		}
		dec.Token() // closing }
	case '[':
		for dec.More() {
			walkRefs(dec, out)
		}
		dec.Token() // closing ]
	}
}

// PBIReportColumns adds the visual edges: from the model column or measure a
// field references to the report/page/visual field node.
func (g *ColumnGraph) PBIReportColumns(model, report string, fields []ReportField) int {
	n := 0
	for _, f := range fields {
		fieldID := report + "/" + f.Page + "/" + f.Visual + ":" + f.Ref
		g.AddColumn(Column{ID: fieldID, DS: report, Name: f.Ref, Kind: ColKindField})
		for _, ref := range DAXRefs(f.Ref) {
			from := measureRef(model, ref)
			g.AddColumn(Column{ID: from, DS: model, Name: ref, Kind: ColKindColumn})
			g.AddEdge(ColEdge{From: from, To: fieldID, Kind: ColVisual, Expr: f.Ref, Src: "pbi", Conf: "high"})
			n++
		}
	}
	return n
}
