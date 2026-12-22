package shellx

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const maxPacketBytes = 1200

type packetFollowup struct {
	Tool   string   `json:"tool"`
	Detail []string `json:"detail,omitempty"`
	Note   string   `json:"note,omitempty"`
}

type failurePacket struct {
	Run       string           `json:"run"`
	Pipeline  string           `json:"pipeline"`
	State     string           `json:"state"`
	Chain     []string         `json:"chain,omitempty"`
	Category  string           `json:"cat,omitempty"`
	Signature string           `json:"sig,omitempty"`
	Rule      string           `json:"rule,omitempty"`
	Message   string           `json:"msg,omitempty"`
	In        string           `json:"in,omitempty"`
	Out       string           `json:"out,omitempty"`
	Runbook   string           `json:"runbook,omitempty"`
	Followups []packetFollowup `json:"follow,omitempty"`
	More      bool             `json:"more,omitempty"`
}

var (
	ssisExecutionID = regexp.MustCompile(`(?i)\bexecution\s*(?:id)?\s*[:=]?\s*(\d{3,19})\b`)
	dbxRunID        = regexp.MustCompile(`(?i)/runs?/(\d{1,19})(?:[/?#]|$)`)
)

func (j *RadarJobs) failurePacket(ctx context.Context, fr failureRun, w *whyWalker, state string, now time.Time) (string, error) {
	p := failurePacket{Run: fr.runID, Pipeline: cutRunes(Redact(fr.pipeline), 60), State: state}
	limit := j.PerFailure
	if limit <= 0 || limit > 20 {
		limit = 20
	}
	hourLimit := j.PerHour
	if hourLimit <= 0 || hourLimit > 200 {
		hourLimit = 200
	}
	if h := now.Unix() / 3600; j.hour != h {
		j.hour, j.used = h, 0
	}
	for i, step := range w.steps {
		if len(p.Chain) < 8 {
			p.Chain = append(p.Chain, cutRunes(Redact(step.Pipeline+"/"+step.Activity), 75))
		} else {
			p.More = true
		}
		if step.Cat == "" {
			continue
		}
		p.Category, p.Signature, p.Rule = step.Cat, step.Sig, step.Rule
		p.Message, p.In, p.Out, p.Runbook = cutRunes(Redact(step.Msg), 180),
			cutRunes(Redact(step.In), 100), cutRunes(Redact(step.Out), 100), cutRunes(Redact(step.Runbook), 80)
		leaf := w.leaves[i]
		for _, name := range strings.Split(step.Follow, ",") {
			if name == "" {
				continue
			}
			if len(p.Followups) >= limit || j.used >= hourLimit {
				p.More = true
				break
			}
			args, note := j.followupArgs(name, leaf)
			f := packetFollowup{Tool: name}
			if note != "" {
				f.Note = note
			} else {
				j.used++
				t, err := j.run(ctx, name, args...)
				if err != nil {
					f.Note = cutRunes(Redact(err.Error()), 90)
				} else {
					for _, row := range t.Rows {
						if name == "adf.ssis-outputs" && (len(row) == 0 || fmt.Sprint(row[0]) != leaf.Activity) {
							continue
						}
						if len(f.Detail) >= 4 {
							p.More = true
							break
						}
						detail := followupDetail(name, t.Cols, row)
						if detail != "" {
							f.Detail = append(f.Detail, detail)
						}
					}
					if len(f.Detail) == 0 {
						f.Note = "no matching records or selected details"
					}
				}
			}
			p.Followups = append(p.Followups, f)
		}
	}
	if p.Category == "" {
		p.More = true
	}
	return encodeFailurePacket(p)
}

func followupDetail(tool string, cols []string, row []any) string {
	if tool == "adf.ssis-outputs" {
		var detail []string
		for _, key := range []string{"blob", "lease", "note"} {
			for i, col := range cols {
				if col == key && i < len(row) && row[i] != nil {
					detail = append(detail, key+"="+fmt.Sprint(row[i]))
				}
			}
		}
		return cutRunes(Redact(strings.Join(detail, " ")), 180)
	}
	if len(cols) == 2 && len(row) == 2 && cols[0] == "key" {
		key := fmt.Sprint(row[0])
		preferred := map[string]string{
			"dbx.run":     "task error trace cluster_end msg",
			"adf.copy":    "err rowsRead rowsCopied from to ir",
			"blob.show":   "lease state modified",
			"blob.leased": "name lease state",
		}[tool]
		if preferred != "" && !strings.Contains(" "+preferred+" ", " "+key+" ") {
			return ""
		}
		return cutRunes(Redact(key+": "+fmt.Sprint(row[1])), 160)
	}
	var selected []string
	for _, key := range []string{"component", "event", "msg", "activity", "reads", "status", "detail", "name", "state", "col", "kind"} {
		for i, col := range cols {
			if col == key && i < len(row) && row[i] != nil {
				selected = append(selected, key+"="+fmt.Sprint(row[i]))
			}
		}
		if len(selected) >= 3 {
			break
		}
	}
	if len(selected) == 0 {
		for i, v := range row {
			if i >= 2 {
				break
			}
			selected = append(selected, fmt.Sprint(v))
		}
	}
	return cutRunes(Redact(strings.Join(selected, " ")), 180)
}

// Keep the event JSON valid: omit detail before omitting a follow-up, and
// report truncation instead of cutting the serialized packet mid-string.
func encodeFailurePacket(p failurePacket) (string, error) {
	for {
		b, err := json.Marshal(p)
		if err != nil {
			return "", err
		}
		if len(b) <= maxPacketBytes {
			return string(b), nil
		}
		p.More = true
		trimmed := false
		for i := len(p.Followups) - 1; i >= 0; i-- {
			if len(p.Followups[i].Detail) > 0 {
				p.Followups[i].Detail = p.Followups[i].Detail[:len(p.Followups[i].Detail)-1]
				trimmed = true
				break
			}
		}
		if trimmed {
			continue
		}
		if len(p.Followups) > 0 {
			p.Followups = p.Followups[:len(p.Followups)-1]
		} else if len(p.Chain) > 1 {
			p.Chain = p.Chain[1:]
		} else if p.Message != "" {
			p.Message = ""
		} else {
			return "", fmt.Errorf("radar: failure packet exceeds %d bytes", maxPacketBytes)
		}
	}
}

func (j *RadarJobs) followupArgs(name string, leaf whyActivity) ([]string, string) {
	switch name {
	case "adf.copy":
		if leaf.Type == "Copy" && leaf.PipelineRunID != "" {
			return []string{leaf.PipelineRunID, leaf.Activity}, ""
		}
		return nil, "leaf is not a Copy activity"
	case "adf.deps":
		if leaf.Pipeline != "" && leaf.PipelineRunID != "" {
			return []string{leaf.Pipeline, leaf.PipelineRunID}, ""
		}
		return nil, "pipeline run is unavailable"
	case "adf.ssis-outputs":
		if leaf.Type == "ExecuteSSISPackage" && leaf.PipelineRunID != "" && leaf.Activity != "" {
			return []string{leaf.PipelineRunID, leaf.Activity}, ""
		}
		return nil, "SSIS pipeline run is unavailable"
	case "adf.ir":
		return nil, ""
	case "ssis.errors":
		if m := ssisExecutionID.FindStringSubmatch(leaf.ErrorMessage); m != nil {
			if len(j.S.cfg.SQLHosts) != 1 {
				return nil, "configure one SSISDB SQL alias"
			}
			for alias := range j.S.cfg.SQLHosts {
				return []string{m[1], "host=" + alias}, ""
			}
		}
		return nil, "SSIS execution id is unavailable"
	case "dbx.run":
		raw := firstString(leaf.Output, "runPageUrl")
		if raw == "" {
			raw = leaf.ErrorMessage
		}
		u := urlTextRe.FindString(raw)
		parsed, err := url.Parse(u)
		if err != nil || parsed == nil || parsed.Scheme != "https" || parsed.User != nil {
			return nil, "trusted Databricks run URL is unavailable"
		}
		alias, ok := ProfileForHost(j.S.cfg.DbxProfiles, parsed.Hostname())
		if !ok {
			return nil, "Databricks URL is not a configured workspace"
		}
		if m := dbxRunID.FindStringSubmatch(parsed.Path + "/" + parsed.Fragment); m != nil {
			return []string{m[1], "ws=" + alias}, ""
		}
		return nil, "Databricks run id is unavailable"
	case "blob.show", "blob.leased":
		u := urlTextRe.FindString(leaf.ErrorMessage)
		parsed, err := url.Parse(u)
		if err != nil || parsed == nil || parsed.Scheme != "https" || parsed.User != nil {
			return nil, "blob URL is unavailable"
		}
		host := strings.ToLower(parsed.Hostname())
		const suffix = ".blob.core.windows.net"
		if !strings.HasSuffix(host, suffix) {
			return nil, "blob URL is not an Azure blob host"
		}
		account := strings.TrimSuffix(host, suffix)
		parts := strings.SplitN(strings.Trim(parsed.Path, "/"), "/", 2)
		if account == "" || len(parts) != 2 {
			return nil, "blob URL needs container and blob"
		}
		path := account + "/" + strings.Join(parts, "/")
		if name == "blob.leased" {
			return []string{account + "/" + parts[0], parts[1]}, ""
		}
		return []string{path}, ""
	case "sql.pk":
		_, out := extractResources(leaf)
		if !strings.HasPrefix(out.Store, "sql:") {
			return nil, "SQL sink table is unavailable"
		}
		parts := strings.SplitN(strings.TrimPrefix(out.Store, "sql:"), "/", 2)
		if len(parts) != 2 {
			return nil, "SQL sink alias is unavailable"
		}
		if _, ok := j.S.cfg.SQLHosts[parts[0]]; !ok {
			return nil, "SQL sink alias is not configured"
		}
		return []string{parts[1], "host=" + parts[0]}, ""
	default:
		return nil, "no read-only follow-up adapter"
	}
}
