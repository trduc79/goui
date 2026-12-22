// Package notify shows a Radar alert on the Windows desktop. The tray/balloon
// is delivered as a Windows toast through PowerShell's Windows.UI.Notifications
// (PowerShell already ships with Windows, so no dependency is added). The
// interface and the Fake keep it testable, and the script is a pure function.
package notify

import (
	"os/exec"
	"strings"
)

// Message is what an alert shows: a title and one line of text.
type Message struct {
	Title string
	Text  string
}

// Notifier shows a message.
type Notifier interface {
	Notify(Message) error
}

// Fake records the messages: tests, and the dashboard-only mode.
type Fake struct{ Got []Message }

// Notify records the message.
func (f *Fake) Notify(m Message) error {
	f.Got = append(f.Got, m)
	return nil
}

// Toast shows a Windows toast with PowerShell.
type Toast struct {
	PS    string // powershell.exe by default
	AppID string // the notifier shown by Windows
}

// Notify runs the toast script.
func (t Toast) Notify(m Message) error {
	exe := t.PS
	if exe == "" {
		exe = "powershell.exe"
	}
	cmd := exec.Command(exe, "-NoProfile", "-NonInteractive", "-Command", toastScript(m, t.AppID))
	cmd.Stdin = nil
	return cmd.Run()
}

// defaultAppID is the PowerShell app id Windows shows for a plain toast.
const defaultAppID = `{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\WindowsPowerShell\v1.0\powershell.exe`

// toastScript builds the PowerShell (ToastText02: a bold title, one line).
// Every value is a single-quoted literal, so a quote or a $ in an alert text
// can never become code.
func toastScript(m Message, appID string) string {
	if appID == "" {
		appID = defaultAppID
	}
	return `[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] > $null
$t = [Windows.UI.Notifications.ToastNotificationManager]::GetTemplateContent([Windows.UI.Notifications.ToastTemplateType]::ToastText02)
$t.GetElementsByTagName("text").Item(0).AppendChild($t.CreateTextNode(` + psQuote(m.Title) + `)) > $null
$t.GetElementsByTagName("text").Item(1).AppendChild($t.CreateTextNode(` + psQuote(m.Text) + `)) > $null
[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier(` + psQuote(appID) + `).Show([Windows.UI.Notifications.ToastNotification]::new($t))`
}

// psQuote is a PowerShell single-quoted literal.
func psQuote(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}
