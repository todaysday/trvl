package scraper

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestDomainHistoryUsesExplicitPersistentPaths(t *testing.T) {
	c := fixtureClient(t, "inspect")
	if c.config.DomainState != "/data/gottem/domain-state.json" || c.config.DomainFailureThreshold != 3 {
		t.Fatal("domain history defaults do not match the deployment contract")
	}
	report, err := c.Fetch(context.Background(), Request{URL: "https://www.example.com/", Expect: "json"})
	if err != nil {
		t.Fatal(err)
	}
	var inspect struct {
		Args []string `json:"args"`
	}
	if err := json.Unmarshal([]byte(*report.Content), &inspect); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(inspect.Args, "|")
	for _, required := range []string{
		"--domain-state|/data/gottem/domain-state.json",
		"--domain-failure-threshold|3",
	} {
		if !strings.Contains(joined, required) {
			t.Errorf("missing domain history argument %s", required)
		}
	}

	dir := t.TempDir()
	config := Config{QuotaConfig: filepath.Join(dir, "quotas.toml"),
		AllowedHosts: []string{"www.example.com"}, DomainFailureThreshold: 4}
	custom, err := New(config)
	if err != nil || custom.config.DomainState != filepath.Join(dir, "domain-state.json") ||
		custom.config.DomainFailureThreshold != 4 {
		t.Fatal("custom quota directory or threshold was not retained")
	}
	config.DomainState = "relative-state.json"
	if _, err := New(config); errorCode(err) != "invalid_config" {
		t.Fatal("relative history path accepted")
	}
	config.DomainState = filepath.Join(dir, "other-domain-state.json")
	config.DomainFailureThreshold = 101
	if _, err := New(config); errorCode(err) != "invalid_config" {
		t.Fatal("out-of-range history threshold accepted")
	}
}

func TestReportPreservesExtractionAndDomainHistoryEvidence(t *testing.T) {
	// This is the CLI schema, not JSON marshalled from the Go types. A dropped
	// or misspelled optional field must fail the compatibility test.
	wire := []byte(`{
		"schema_version":1,"ok":true,"url":"https://www.example.com/",
		"route":"fixture.extracted","provider":"fixture","http_status":200,
		"content_type":"application/json","content_origin":"extracted_document",
		"content":"[]","elapsed_ms":15,"budget_spent_milli":2,
		"attempts":[
			{"route":"fixture.blocked","provider":"fixture","status":"domain_blocked",
			 "dispatched":false,"elapsed_ms":0,"cost_milli":0,
			 "domain_health":{"blocked":true,"consecutive_failures":3,"failure_threshold":3},
			 "error":{"code":"domain_blocked","message":"route blocked for this domain"}},
			{"route":"fixture.extracted","provider":"fixture","status":"ok",
			 "dispatched":true,"elapsed_ms":15,"cost_milli":2,
			 "domain_health":{"blocked":false,"consecutive_failures":0,"failure_threshold":3}}
		]
	}`)
	report, err := decodeReport(wire, DefaultMaxResponseBytes)
	if err != nil {
		t.Fatal(err)
	}
	if report.ContentOrigin != "extracted_document" || len(report.Attempts) != 2 {
		t.Fatal("content origin or attempts were lost")
	}
	blocked, success := report.Attempts[0].DomainHealth, report.Attempts[1].DomainHealth
	if report.Attempts[0].Status != "domain_blocked" || blocked == nil || !blocked.Blocked ||
		blocked.ConsecutiveFailures != 3 || blocked.FailureThreshold != 3 ||
		success == nil || success.Blocked || success.ConsecutiveFailures != 0 {
		t.Fatal("domain history evidence was lost")
	}
}
