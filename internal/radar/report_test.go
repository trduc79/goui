package radar

import (
	"strings"
	"testing"
)

func TestReportDefinition(t *testing.T) {
	def := []byte(`{"name":"Sales Daily","sections":[
	 {"name":"s1","displayName":"Overview","visualContainers":[
	   {"config":{"name":"v1","singleVisual":{"visualType":"barChart","projections":{
	     "Values":[{"queryRef":"Sum(Sales[NetAmountUSD])"}],
	     "Category":[{"queryRef":"'Date'[Year]"}]}}}},
	   {"config":"{\"name\":\"v2\",\"singleVisual\":{\"visualType\":\"card\",\"projections\":{\"Values\":[{\"queryRef\":\"[Revenue]\"}]}}}"},
	   {"config":"{not json"}
	 ]}
	]}`)
	fields, err := ParseReportDef(def)
	if err != nil {
		t.Fatal(err)
	}
	if len(fields) != 3 {
		t.Fatalf("fields = %+v", fields)
	}
	if fields[0].Page != "Overview" || fields[0].Visual != "v1" || fields[0].Ref != "Sum(Sales[NetAmountUSD])" {
		t.Errorf("first = %+v", fields[0])
	}
	// The config given as a JSON string is read too.
	if fields[2].Visual != "v2" || fields[2].Ref != "[Revenue]" {
		t.Errorf("third = %+v", fields[2])
	}

	g := NewColumnGraph()
	model, report := "pbi:model:Finance/Sales", "pbi:report:Finance/Sales Daily"
	if n := g.PBIReportColumns(model, report, fields); n != 3 {
		t.Errorf("edges = %d", n)
	}
	fieldID := report + "/Overview/v1:Sum(Sales[NetAmountUSD])"
	if up := g.Upstream(fieldID, 0); len(up) != 1 || up[0] != model+"/Sales:NetAmountUSD" {
		t.Errorf("upstream = %v", up)
	}
	if up := g.Upstream(report+"/Overview/v1:'Date'[Year]", 0); len(up) != 1 || up[0] != model+"/Date:Year" {
		t.Errorf("date upstream = %v", up)
	}
	// A measure field points at the measure.
	if up := g.Upstream(report+"/Overview/v2:[Revenue]", 0); len(up) != 1 || up[0] != model+"/[Revenue]" {
		t.Errorf("measure upstream = %v", up)
	}
	if _, err := ParseReportDef([]byte("{")); err == nil || !strings.Contains(err.Error(), "report definition") {
		t.Errorf("bad JSON = %v", err)
	}
}
