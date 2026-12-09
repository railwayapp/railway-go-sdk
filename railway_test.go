package railway

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestProjectGraph(t *testing.T) {
	web := ServiceNamed("web", ServiceConfig{
		"build": "go build -o app .",
		"start": "./app",
	})
	graph := ProjectNamed("demo", []any{web}).Graph()
	if graph["name"] != "demo" {
		t.Fatalf("name: %v", graph["name"])
	}
	resources, ok := graph["resources"].([]any)
	if !ok || len(resources) != 1 {
		t.Fatalf("resources: %v", graph["resources"])
	}
	node, ok := resources[0].(map[string]any)
	if !ok {
		t.Fatalf("node type: %T", resources[0])
	}
	if node["type"] != "service" || node["name"] != "web" || node["address"] != "service.web" {
		t.Fatalf("node: %v", node)
	}
	build, _ := node["build"].(map[string]any)
	deploy, _ := node["deploy"].(map[string]any)
	if build["buildCommand"] != "go build -o app ." || deploy["startCommand"] != "./app" {
		t.Fatalf("commands: %v %v", build, deploy)
	}
}

func TestProjectVariablesPolicy(t *testing.T) {
	web := ServiceNamed("web", nil)
	cases := []struct {
		name    string
		project Project
		want    any
	}{
		{"unset", ProjectNamed("demo", []any{web}), nil},
		{"empty config", ProjectNamed("demo", []any{web}, ProjectConfig{}), nil},
		{"managed", ProjectNamed("demo", []any{web}, ProjectConfig{Variables: &VariablesPolicy{Managed: true}}), map[string]any{"managed": true}},
		{"unmanaged", ProjectNamed("demo", []any{web}, ProjectConfig{Variables: &VariablesPolicy{}}), map[string]any{"managed": false}},
		{"ignore", ProjectNamed("demo", []any{web}, ProjectConfig{Variables: &VariablesPolicy{Managed: true, Ignore: []string{"DOPPLER_*", "web/SECRET"}}}), map[string]any{"managed": true, "ignore": []string{"DOPPLER_*", "web/SECRET"}}},
		{"pinned", ProjectPinned("demo", "00000000-0000-0000-0000-000000000000", []any{web}, ProjectConfig{Variables: &VariablesPolicy{Managed: false}}), map[string]any{"managed": false}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := tc.project.Graph()["variables"]
			if tc.want == nil {
				if ok {
					t.Fatalf("variables should be absent: %v", got)
				}
				return
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("variables: %#v, want %#v", got, tc.want)
			}
		})
	}

	out, err := json.Marshal(ProjectNamed("demo", nil, ProjectConfig{Variables: &VariablesPolicy{Managed: true, Ignore: []string{"A_*"}}}).Graph())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"variables":{"ignore":["A_*"],"managed":true}`) {
		t.Fatalf("json: %s", out)
	}
}

func TestGithubEnvAndGroup(t *testing.T) {
	db := Postgres("db")
	api := ServiceNamed("api", ServiceConfig{
		"source":  Github("org/api"),
		"start":   "./api",
		"env":     map[string]any{"DATABASE_URL": db.Env("DATABASE_URL"), "NAME": "api"},
		"domains": []any{"api.example.com"},
		"replicas": 2,
	})
	data := Volume("data")
	web := ServiceNamed("web", ServiceConfig{
		"start":        "./app",
		"volumeMounts": map[string]any{"/data": data},
	})
	graph := ProjectNamed("demo", Group("app", []any{api, web, data})).Graph()
	resources := graph["resources"].([]any)
	if len(resources) != 4 {
		t.Fatalf("resources: %d", len(resources))
	}
	apiNode := resources[1].(map[string]any)
	if apiNode["kind"] != "github" {
		t.Fatalf("kind: %v", apiNode["kind"])
	}
	variables := apiNode["variables"].(map[string]any)
	ref := variables["DATABASE_URL"].(map[string]any)
	if ref["resource"] != "database.db" {
		t.Fatalf("ref: %v", ref)
	}
	if apiNode["groupId"] != "app" {
		t.Fatalf("groupId: %v", apiNode["groupId"])
	}
	webNode := resources[2].(map[string]any)
	attachments := webNode["volumeAttachments"].(map[string]any)
	if attachments["data"].(map[string]any)["volume"] != "volume.data" {
		t.Fatalf("attachments: %v", attachments)
	}
}

func TestRedisDefaults(t *testing.T) {
	node := Redis("cache").Graph()
	if node["image"] != "redis:8.2" || node["defaultMountPath"] != "/bitnami" || node["output"] != "REDIS_URL" {
		t.Fatalf("redis: %v", node)
	}
	if source := node["source"].(map[string]any); source["image"] != "redis:8.2" {
		t.Fatalf("source: %v", source)
	}
	if node := Redis("cache", map[string]any{"image": "redis:7"}).Graph(); node["image"] != "redis:7" {
		t.Fatalf("override: %v", node["image"])
	}
}

func TestNetworking(t *testing.T) {
	marshal := func(config ServiceConfig) string {
		t.Helper()
		out, err := json.Marshal(ServiceNamed("web", config).Graph()["networking"])
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	cases := []struct {
		name   string
		config ServiceConfig
		want   string
	}{
		{"empty config has no networking", ServiceConfig{}, `null`},
		{"declared nil entries survive", ServiceConfig{"networking": map[string]any{
			"customDomains": map[string]any{"old.example.com": nil},
			"tcpProxies":    map[string]any{"5432": nil},
		}}, `{"customDomains":{"old.example.com":null},"tcpProxies":{"5432":null}}`},
		{"typed declared maps survive", ServiceConfig{"networking": map[string]any{
			"customDomains": map[string]map[string]any{"old.example.com": nil},
		}}, `{"customDomains":{"old.example.com":null}}`},
		{"domains merge over declared", ServiceConfig{
			"domains":    []any{"a.example.com", map[string]any{"domain": "b.example.com", "port": 3000}},
			"networking": map[string]any{"customDomains": map[string]any{"old.example.com": nil, "a.example.com": map[string]any{"port": 1}}},
		}, `{"customDomains":{"a.example.com":{"port":8080},"b.example.com":{"port":3000},"old.example.com":null}}`},
		{"tcp merges over declared", ServiceConfig{
			"tcp":        []any{6379},
			"networking": map[string]any{"tcpProxies": map[string]any{"5432": nil}},
		}, `{"tcpProxies":{"5432":null,"6379":{}}}`},
		{"tcpProxies shorthand", ServiceConfig{"tcpProxies": []any{"5432"}}, `{"tcpProxies":{"5432":{}}}`},
		{"other networking keys kept", ServiceConfig{
			"domains":    []any{"a.example.com"},
			"networking": map[string]any{"serviceDomains": map[string]any{"web.up.railway.app": map[string]any{"port": 8080}}},
		}, `{"customDomains":{"a.example.com":{"port":8080}},"serviceDomains":{"web.up.railway.app":{"port":8080}}}`},
		{"typed nil declared map dropped", ServiceConfig{"networking": map[string]any{
			"customDomains": map[string]any(nil),
		}}, `null`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := marshal(tc.config); got != tc.want {
				t.Fatalf("networking: %s, want %s", got, tc.want)
			}
		})
	}
	if _, ok := ServiceNamed("web", nil).Graph()["networking"]; ok {
		t.Fatal("networking should be absent")
	}
}

func TestVolumeBackupSchedules(t *testing.T) {
	attachment := func(volume Resource) map[string]any {
		t.Helper()
		node := ServiceNamed("web", ServiceConfig{"volumeMounts": map[string]any{"/data": volume}}).Graph()
		return node["volumeAttachments"].(map[string]any)["data"].(map[string]any)
	}

	withBackups := Volume("data", map[string]any{"sizeMB": 1024, "backupSchedules": []string{"DAILY", "WEEKLY"}})
	if got := withBackups.Graph()["backupSchedules"]; !reflect.DeepEqual(got, []string{"DAILY", "WEEKLY"}) {
		t.Fatalf("volume node: %v", got)
	}
	got := attachment(withBackups)
	if !reflect.DeepEqual(got["backupSchedules"], []string{"DAILY", "WEEKLY"}) {
		t.Fatalf("attachment backupSchedules: %v", got)
	}
	if !reflect.DeepEqual(got["volumeConfig"], map[string]any{"sizeMB": 1024}) {
		t.Fatalf("volumeConfig: %v", got["volumeConfig"])
	}
	out, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `{"backupSchedules":["DAILY","WEEKLY"],"mountPath":"/data","volume":"volume.data","volumeConfig":{"sizeMB":1024}}` {
		t.Fatalf("json: %s", out)
	}

	for name, volume := range map[string]Resource{
		"unset":     Volume("data"),
		"nil":       Volume("data", map[string]any{"backupSchedules": nil}),
		"typed nil": Volume("data", map[string]any{"backupSchedules": []string(nil)}),
	} {
		if _, ok := volume.Graph()["backupSchedules"]; ok {
			t.Fatalf("%s: volume node has backupSchedules", name)
		}
		if _, ok := attachment(volume)["backupSchedules"]; ok {
			t.Fatalf("%s: attachment has backupSchedules", name)
		}
		if _, ok := volume.Graph()["config"].(map[string]any)["backupSchedules"]; ok {
			t.Fatalf("%s: config has backupSchedules", name)
		}
	}

	node := ServiceNamed("web", ServiceConfig{"volumeMounts": map[string]any{"/data": Volume("data")}}).Graph()
	if _, ok := node["volumeMounts"]; ok {
		t.Fatalf("volumeMounts should be absent: %v", node["volumeMounts"])
	}
}

func TestContextHelpers(t *testing.T) {
	ctx := NewContext(Context{Environment: "prod"})
	if !ctx.IsEnvironment("prod") || ctx.IsEnvironment("dev") {
		t.Fatalf("environment: %v", ctx.Environment)
	}
	if Shared("STRIPE_KEY")["name"] != "STRIPE_KEY" {
		t.Fatalf("shared")
	}
	if len(ctx.RandomString("secret", 12)) != 24 {
		t.Fatalf("random")
	}
}

func TestRefAndPreserve(t *testing.T) {
	db := Postgres("db")
	got := Ref(db, "DATABASE_URL")
	if got["type"] != "reference" || got["resource"] != "database.db" {
		t.Fatalf("ref: %v", got)
	}
	if Preserve()["type"] != "preserve" {
		t.Fatalf("preserve")
	}
	if Image("nginx:latest")["type"] != "image" {
		t.Fatalf("image")
	}
	if Bucket("assets").Address() != "bucket.assets" {
		t.Fatalf("bucket")
	}
}

func TestTracing(t *testing.T) {
	web := ServiceNamed("web", ServiceConfig{
		"start":   "./app",
		"tracing": map[string]any{"enabled": true, "autoInstrumentation": true},
	})
	tracing, _ := web.Graph()["tracing"].(map[string]any)
	if tracing["enabled"] != true || tracing["autoInstrumentation"] != true {
		t.Fatalf("tracing: %v", web.Graph()["tracing"])
	}

	worker := Fn("worker", ServiceConfig{"tracing": map[string]any{"enabled": true}})
	tracing, _ = worker.Graph()["tracing"].(map[string]any)
	if worker.Graph()["kind"] != "function" || tracing["enabled"] != true {
		t.Fatalf("function tracing: %v", worker.Graph())
	}

	// No switches is no block; nil switches are dropped.
	empty := ServiceNamed("empty", ServiceConfig{"tracing": map[string]any{}})
	if _, ok := empty.Graph()["tracing"]; ok {
		t.Fatalf("empty tracing: %v", empty.Graph()["tracing"])
	}
	partial := ServiceNamed("partial", ServiceConfig{"tracing": map[string]any{"enabled": true, "autoInstrumentation": nil}})
	tracing, _ = partial.Graph()["tracing"].(map[string]any)
	if len(tracing) != 1 || tracing["enabled"] != true {
		t.Fatalf("partial tracing: %v", tracing)
	}

	if _, ok := Postgres("db").Graph()["tracing"]; ok {
		t.Fatalf("database carries tracing")
	}
}

func TestImageAutoUpdates(t *testing.T) {
	expectPanic := func(name string, fn func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Fatalf("%s: expected panic", name)
			}
		}()
		fn()
	}
	window := func(got any) map[string]any {
		t.Helper()
		schedule, _ := got.([]any)
		if len(schedule) != 1 {
			t.Fatalf("schedule: %v", got)
		}
		return schedule[0].(map[string]any)
	}

	typed := Image("nginx:latest", map[string]any{"autoUpdates": AutoUpdates{
		Type:     AutoUpdatesPatch,
		Schedule: []AutoUpdateWindow{{Day: 6, StartHour: 2, EndHour: 6}},
	}})
	auto, _ := typed["autoUpdates"].(map[string]any)
	if auto["type"] != "patch" || len(auto) != 2 {
		t.Fatalf("typed autoUpdates: %v", auto)
	}
	if w := window(auto["schedule"]); w["day"] != 6 || w["startHour"] != 2 || w["endHour"] != 6 {
		t.Fatalf("typed window: %v", w)
	}

	// The raw map form keeps working and is normalised to the same graph.
	raw := Image("ghcr.io/acme/api:1", map[string]any{"autoUpdates": map[string]any{
		"type":     "patch",
		"schedule": []any{map[string]any{"day": 6, "startHour": 2, "endHour": 6}},
	}})
	if !reflect.DeepEqual(raw["autoUpdates"], typed["autoUpdates"]) {
		t.Fatalf("raw %v != typed %v", raw["autoUpdates"], typed["autoUpdates"])
	}
	// JSON-decoded numbers are floats; integral ones are accepted.
	floats := Image("nginx", map[string]any{"autoUpdates": map[string]any{
		"schedule": []any{map[string]any{"day": 0.0, "startHour": 0.0, "endHour": 24.0}},
	}})
	if w := window(floats["autoUpdates"].(map[string]any)["schedule"]); w["day"] != 0 || w["endHour"] != 24 {
		t.Fatalf("float window: %v", w)
	}

	// Zero values are omitted; a nil schedule leaves the window unset.
	policyOnly := Image("nginx", map[string]any{"autoUpdates": AutoUpdates{Type: AutoUpdatesMinor}})
	if got := policyOnly["autoUpdates"]; !reflect.DeepEqual(got, map[string]any{"type": "minor"}) {
		t.Fatalf("policy only: %v", got)
	}
	if _, ok := Image("nginx", map[string]any{"autoUpdates": AutoUpdates{}})["autoUpdates"]; ok {
		t.Fatalf("empty AutoUpdates should be dropped")
	}

	expectPanic("day 7", func() {
		Image("nginx", map[string]any{"autoUpdates": AutoUpdates{Schedule: []AutoUpdateWindow{{Day: 7, StartHour: 0, EndHour: 1}}}})
	})
	expectPanic("startHour 24", func() {
		Image("nginx", map[string]any{"autoUpdates": AutoUpdates{Schedule: []AutoUpdateWindow{{Day: 1, StartHour: 24, EndHour: 24}}}})
	})
	expectPanic("endHour 25", func() {
		Image("nginx", map[string]any{"autoUpdates": AutoUpdates{Schedule: []AutoUpdateWindow{{Day: 1, StartHour: 0, EndHour: 25}}}})
	})
	expectPanic("end before start", func() {
		Image("nginx", map[string]any{"autoUpdates": AutoUpdates{Schedule: []AutoUpdateWindow{{Day: 1, StartHour: 6, EndHour: 6}}}})
	})
	expectPanic("bad policy", func() {
		Image("nginx", map[string]any{"autoUpdates": AutoUpdates{Type: "weekly"}})
	})
	expectPanic("raw bad window", func() {
		Image("nginx", map[string]any{"autoUpdates": map[string]any{"schedule": []any{map[string]any{"day": 6, "startHour": 2}}}})
	})
	expectPanic("raw unknown field", func() {
		Image("nginx", map[string]any{"autoUpdates": map[string]any{"schedule": []any{map[string]any{"day": 6, "startHour": 2, "endHour": 6, "tz": "UTC"}}}})
	})
	expectPanic("raw bad shape", func() {
		Image("nginx", map[string]any{"autoUpdates": "patch"})
	})
	expectPanic("unsupported registry", func() {
		Image("quay.io/acme/api", map[string]any{"autoUpdates": AutoUpdates{Type: AutoUpdatesPatch}})
	})
	expectPanic("github source", func() {
		Github("acme/api", map[string]any{"autoUpdates": AutoUpdates{Type: AutoUpdatesPatch}})
	})
}

func TestServiceCdn(t *testing.T) {
	expectPanic := func(name string, fn func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Fatalf("%s: expected panic", name)
			}
		}()
		fn()
	}
	cdnOf := func(svc Service) map[string]any {
		t.Helper()
		cdn, _ := svc.Graph()["cdn"].(map[string]any)
		return cdn
	}

	// The CLI compiles `cdn` into `services[id].cdn` and Railway serialises
	// only the knobs that differ from the defaults, so the SDK passes the block
	// through rather than filling defaults in.
	swr := false
	typed := ServiceNamed("docs", ServiceConfig{"cdn": ServiceCdn{
		Enabled:              true,
		DefaultTtlSeconds:    86400,
		HtmlCaching:          ServiceCdnHtmlCachingForce,
		StaleWhileRevalidate: &swr,
		PurgeOnDeploy:        ServiceCdnPurgeOnDeployAll,
	}})
	want := map[string]any{
		"enabled":              true,
		"defaultTtlSeconds":    86400,
		"htmlCaching":          "force",
		"staleWhileRevalidate": false,
		"purgeOnDeploy":        "all",
	}
	if got := cdnOf(typed); !reflect.DeepEqual(got, want) {
		t.Fatalf("typed cdn: %v", got)
	}

	// The raw map form `railway config pull` writes is normalised to the same graph.
	raw := ServiceNamed("docs", ServiceConfig{"cdn": map[string]any{
		"enabled":              true,
		"defaultTtlSeconds":    86400.0, // JSON-decoded numbers are floats.
		"htmlCaching":          "force",
		"staleWhileRevalidate": false,
		"purgeOnDeploy":        "all",
	}})
	if got := cdnOf(raw); !reflect.DeepEqual(got, want) {
		t.Fatalf("raw cdn: %v", got)
	}

	// {enabled: true} is a service caching with the defaults; nothing is filled in.
	enabled := ServiceNamed("web", ServiceConfig{"cdn": ServiceCdn{Enabled: true}})
	if got := cdnOf(enabled); !reflect.DeepEqual(got, map[string]any{"enabled": true}) {
		t.Fatalf("enabled only: %v", got)
	}
	disabled := ServiceNamed("web", ServiceConfig{"cdn": map[string]any{"enabled": false}})
	if got := cdnOf(disabled); !reflect.DeepEqual(got, map[string]any{"enabled": false}) {
		t.Fatalf("disabled: %v", got)
	}
	worker := Fn("worker", ServiceConfig{"cdn": ServiceCdn{Enabled: true}})
	if worker.Graph()["kind"] != "function" || cdnOf(worker)["enabled"] != true {
		t.Fatalf("function cdn: %v", worker.Graph())
	}

	// Unknown raw keys pass through so a newer `railway config pull` still evaluates.
	future := ServiceNamed("web", ServiceConfig{"cdn": map[string]any{"enabled": true, "compression": "br"}})
	if got := cdnOf(future); got["compression"] != "br" {
		t.Fatalf("unknown key: %v", got)
	}

	// No knobs is no block; nil knobs are dropped.
	for name, cfg := range map[string]ServiceConfig{
		"absent":  {},
		"nil":     {"cdn": nil},
		"nil ptr": {"cdn": (*ServiceCdn)(nil)},
		"empty":   {"cdn": map[string]any{}},
		"nils":    {"cdn": map[string]any{"enabled": nil, "htmlCaching": nil}},
	} {
		if _, ok := ServiceNamed("web", cfg).Graph()["cdn"]; ok {
			t.Fatalf("%s: cdn should be dropped", name)
		}
	}
	if _, ok := Postgres("db").Graph()["cdn"]; ok {
		t.Fatalf("database carries cdn")
	}

	expectPanic("bad htmlCaching", func() {
		ServiceNamed("web", ServiceConfig{"cdn": ServiceCdn{Enabled: true, HtmlCaching: "always"}})
	})
	expectPanic("raw bad purgeOnDeploy", func() {
		ServiceNamed("web", ServiceConfig{"cdn": map[string]any{"purgeOnDeploy": "none"}})
	})
	expectPanic("negative ttl", func() {
		ServiceNamed("web", ServiceConfig{"cdn": ServiceCdn{Enabled: true, DefaultTtlSeconds: -1}})
	})
	expectPanic("fractional ttl", func() {
		ServiceNamed("web", ServiceConfig{"cdn": map[string]any{"defaultTtlSeconds": 1.5}})
	})
	expectPanic("string enabled", func() {
		ServiceNamed("web", ServiceConfig{"cdn": map[string]any{"enabled": "yes"}})
	})
	expectPanic("bad shape", func() {
		ServiceNamed("web", ServiceConfig{"cdn": true})
	})
}

func TestEdgeRules(t *testing.T) {
	expectPanic := func(name string, fn func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Fatalf("%s: expected panic", name)
			}
		}()
		fn()
	}
	rulesOf := func(svc Service) []any {
		t.Helper()
		rules, _ := svc.Graph()["edgeRules"].([]any)
		return rules
	}

	// The CLI compiles `edgeRules` into `services[id].edgeRules` and backboard
	// canonicalises the list (sorted by priority, defaults dropped), so the SDK
	// passes it through verbatim rather than sorting or stripping defaults.
	disabled := false
	typed := ServiceNamed("web", ServiceConfig{"edgeRules": EdgeRules{
		{
			Description: "block the scanner",
			Priority:    10,
			Enabled:     &disabled,
			Mode:        EdgeRuleModeEnforce,
			If: EdgeRuleExpr{And: []EdgeRuleExpr{
				{Attr: "http.path", Op: "matches", Value: "/admin/*"},
				{Not: &EdgeRuleExpr{Attr: "ipv4.src", Op: "in", Value: []string{"10.0.0.0/8"}}},
			}},
			Then: EdgeRuleThen{Action: EdgeRuleActionBlock, Params: map[string]any{"status": 403}},
		},
		{
			Priority: 0,
			If:       EdgeRuleExpr{Attr: "http.header", Key: "x-canary", Op: "eq", Value: "1"},
			Then:     EdgeRuleThen{Action: EdgeRuleActionCacheOverride, Params: map[string]any{"bypass": true}},
		},
	}})
	want := []any{
		map[string]any{
			"description": "block the scanner",
			"priority":    10,
			"enabled":     false,
			"mode":        "enforce",
			"if": map[string]any{"and": []any{
				map[string]any{"attr": "http.path", "op": "matches", "value": "/admin/*"},
				map[string]any{"not": map[string]any{"attr": "ipv4.src", "op": "in", "value": []string{"10.0.0.0/8"}}},
			}},
			"then": map[string]any{"action": "block", "params": map[string]any{"status": 403}},
		},
		map[string]any{
			"priority": 0,
			"if":       map[string]any{"attr": "http.header", "key": "x-canary", "op": "eq", "value": "1"},
			"then":     map[string]any{"action": "cache_override", "params": map[string]any{"bypass": true}},
		},
	}
	if got := rulesOf(typed); !reflect.DeepEqual(got, want) {
		t.Fatalf("typed edgeRules: %v", got)
	}

	// The raw list form `railway config pull` writes is normalised to the same graph.
	raw := ServiceNamed("web", ServiceConfig{"edgeRules": []any{
		map[string]any{
			"description": "block the scanner",
			"priority":    10.0, // JSON-decoded numbers are floats.
			"enabled":     false,
			"mode":        "enforce",
			"if": map[string]any{"and": []any{
				map[string]any{"attr": "http.path", "op": "matches", "value": "/admin/*"},
				map[string]any{"not": map[string]any{"attr": "ipv4.src", "op": "in", "value": []any{"10.0.0.0/8"}}},
			}},
			"then": map[string]any{"action": "block", "params": map[string]any{"status": 403}},
		},
		map[string]any{
			"priority": 0.0,
			"if":       map[string]any{"attr": "http.header", "key": "x-canary", "op": "eq", "value": "1"},
			"then":     map[string]any{"action": "cache_override", "params": map[string]any{"bypass": true}},
		},
	}})
	if got := rulesOf(raw); !reflect.DeepEqual(got, want) {
		t.Fatalf("raw edgeRules: %v", got)
	}

	// Functions carry the list too, and nothing is filled in for an omitted default.
	worker := Fn("worker", ServiceConfig{"edgeRules": EdgeRules{{
		Priority: 5,
		If:       EdgeRuleExpr{Or: []EdgeRuleExpr{{Attr: "http.host", Op: "eq", Value: "a.example.com"}}},
		Then:     EdgeRuleThen{Action: EdgeRuleActionAllow},
	}}})
	minimal := []any{map[string]any{
		"priority": 5,
		"if":       map[string]any{"or": []any{map[string]any{"attr": "http.host", "op": "eq", "value": "a.example.com"}}},
		"then":     map[string]any{"action": "allow"},
	}}
	if worker.Graph()["kind"] != "function" || !reflect.DeepEqual(rulesOf(worker), minimal) {
		t.Fatalf("function edgeRules: %v", worker.Graph())
	}

	// Unknown raw keys pass through so a newer `railway config pull` still evaluates.
	future := ServiceNamed("web", ServiceConfig{"edgeRules": []any{map[string]any{
		"priority": 1,
		"if":       map[string]any{"attr": "http.host", "op": "eq", "value": "x"},
		"then":     map[string]any{"action": "challenge"},
		"tags":     []any{"bots"},
	}}})
	if got := rulesOf(future); len(got) != 1 || !reflect.DeepEqual(got[0].(map[string]any)["tags"], []any{"bots"}) {
		t.Fatalf("unknown key: %v", got)
	}

	// No rules is no list.
	for name, cfg := range map[string]ServiceConfig{
		"absent":    {},
		"nil":       {"edgeRules": nil},
		"nil ptr":   {"edgeRules": (*EdgeRules)(nil)},
		"empty":     {"edgeRules": EdgeRules{}},
		"empty raw": {"edgeRules": []any{}},
	} {
		if _, ok := ServiceNamed("web", cfg).Graph()["edgeRules"]; ok {
			t.Fatalf("%s: edgeRules should be dropped", name)
		}
	}
	if _, ok := Postgres("db").Graph()["edgeRules"]; ok {
		t.Fatalf("database carries edgeRules")
	}

	clause := EdgeRuleExpr{Attr: "http.host", Op: "eq", Value: "x"}
	expectPanic("bad action", func() {
		ServiceNamed("web", ServiceConfig{"edgeRules": EdgeRules{{If: clause, Then: EdgeRuleThen{Action: "drop"}}}})
	})
	expectPanic("bad mode", func() {
		ServiceNamed("web", ServiceConfig{"edgeRules": EdgeRules{{Mode: "monitor", If: clause, Then: EdgeRuleThen{Action: EdgeRuleActionAllow}}}})
	})
	expectPanic("empty condition", func() {
		ServiceNamed("web", ServiceConfig{"edgeRules": EdgeRules{{If: EdgeRuleExpr{}, Then: EdgeRuleThen{Action: EdgeRuleActionAllow}}}})
	})
	expectPanic("clause and combinator", func() {
		ServiceNamed("web", ServiceConfig{"edgeRules": EdgeRules{{
			If:   EdgeRuleExpr{Attr: "http.host", Op: "eq", Value: "x", Not: &clause},
			Then: EdgeRuleThen{Action: EdgeRuleActionAllow},
		}}})
	})
	expectPanic("numeric value", func() {
		ServiceNamed("web", ServiceConfig{"edgeRules": EdgeRules{{
			If:   EdgeRuleExpr{Attr: "http.host", Op: "eq", Value: 1},
			Then: EdgeRuleThen{Action: EdgeRuleActionAllow},
		}}})
	})
	expectPanic("raw missing priority", func() {
		ServiceNamed("web", ServiceConfig{"edgeRules": []any{map[string]any{
			"if": map[string]any{"attr": "http.host", "op": "eq", "value": "x"}, "then": map[string]any{"action": "allow"},
		}}})
	})
	expectPanic("raw fractional priority", func() {
		ServiceNamed("web", ServiceConfig{"edgeRules": []any{map[string]any{
			"priority": 1.5, "if": map[string]any{"attr": "http.host", "op": "eq", "value": "x"}, "then": map[string]any{"action": "allow"},
		}}})
	})
	expectPanic("raw missing then", func() {
		ServiceNamed("web", ServiceConfig{"edgeRules": []any{map[string]any{
			"priority": 1, "if": map[string]any{"attr": "http.host", "op": "eq", "value": "x"},
		}}})
	})
	expectPanic("raw bad params", func() {
		ServiceNamed("web", ServiceConfig{"edgeRules": []any{map[string]any{
			"priority": 1, "if": map[string]any{"attr": "http.host", "op": "eq", "value": "x"}, "then": map[string]any{"action": "block", "params": 403},
		}}})
	})
	expectPanic("bad shape", func() {
		ServiceNamed("web", ServiceConfig{"edgeRules": map[string]any{"priority": 1}})
	})
}

func TestFnCodeFile(t *testing.T) {
	code, err := os.ReadFile("testdata/hook.ts")
	if err != nil {
		t.Fatal(err)
	}
	// A relative codeFile resolves against this file's directory, not the
	// working directory: move away and the lookup must still succeed.
	wd, _ := os.Getwd()
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(wd)

	worker := Fn("worker", ServiceConfig{
		"codeFile": "testdata/hook.ts",
		"env":      map[string]any{"NAME": "worker"},
	})
	node := worker.Graph()
	if node["kind"] != "function" {
		t.Fatalf("kind: %v", node["kind"])
	}
	source, _ := node["source"].(map[string]any)
	if source["type"] != "image" || source["image"] != FunctionImages["bun"] {
		t.Fatalf("source: %v", source)
	}
	deploy, _ := node["deploy"].(map[string]any)
	start, _ := deploy["startCommand"].(string)
	if !strings.HasPrefix(start, "./run.sh ") {
		t.Fatalf("startCommand: %q", start)
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(start, "./run.sh "))
	if err != nil || string(decoded) != string(code) {
		t.Fatalf("decoded: %q %v", decoded, err)
	}
	for _, key := range []string{"codeFile", "runtime"} {
		if _, ok := node[key]; ok {
			t.Fatalf("%s leaked into the graph: %v", key, node)
		}
	}
	// The caller's config is neither mutated nor replaced.
	if worker.Config["codeFile"] != "testdata/hook.ts" {
		t.Fatalf("config: %v", worker.Config)
	}
	variables := node["variables"].(map[string]any)
	if variables["NAME"].(map[string]any)["value"] != "worker" {
		t.Fatalf("variables: %v", variables)
	}

	// An absolute path is used as is.
	absolute := filepath.Join(t.TempDir(), "abs.ts")
	if err := os.WriteFile(absolute, []byte("export {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if Fn("abs", ServiceConfig{"codeFile": absolute}).Graph()["deploy"].(map[string]any)["startCommand"] != FunctionStartCommand("export {}") {
		t.Fatalf("absolute codeFile")
	}

	// Explicit runtime, and an explicit source to pin another image version.
	explicit := Fn("explicit", ServiceConfig{"codeFile": "testdata/hook.ts", "runtime": "bun"}).Graph()
	if explicit["source"].(map[string]any)["image"] != FunctionImages["bun"] {
		t.Fatalf("explicit runtime: %v", explicit["source"])
	}
	pinned := Fn("pinned", ServiceConfig{
		"codeFile": "testdata/hook.ts",
		"source":   Image("ghcr.io/railwayapp/function-bun:1.2.16"),
	}).Graph()
	if pinned["source"].(map[string]any)["image"] != "ghcr.io/railwayapp/function-bun:1.2.16" {
		t.Fatalf("pinned source: %v", pinned["source"])
	}

	// No codeFile and no runtime is the old behaviour: a function node with
	// whatever the caller declared, and no synthesised source.
	plain := Fn("plain", ServiceConfig{"start": "./run.sh abc"}).Graph()
	if _, ok := plain["source"]; ok || plain["kind"] != "function" {
		t.Fatalf("plain: %v", plain)
	}
}

func TestFnCodeLimit(t *testing.T) {
	// The kernel caps one argv entry at 128 KiB; after the "./run.sh " prefix
	// the base64 has room for 98295 source bytes. Railway derives the same.
	if FunctionSourceMaxBytes != 98295 {
		t.Fatalf("limit: %d", FunctionSourceMaxBytes)
	}
	atLimit := strings.Repeat("a", FunctionSourceMaxBytes)
	command := FunctionStartCommand(atLimit)
	if !strings.HasPrefix(command, "./run.sh ") || len(command) > 128*1024-1 {
		t.Fatalf("at limit: %d bytes", len(command))
	}
	msg := mustPanic(t, func() { FunctionStartCommand(atLimit + "a") })
	if msg != "Function source code is 98296 bytes; the limit is 98295 bytes" {
		t.Fatalf("limit message: %q", msg)
	}
	// Through a file, and in bytes, not runes: a multi-byte character counts
	// its UTF-8 width.
	big := filepath.Join(t.TempDir(), "big.ts")
	if err := os.WriteFile(big, []byte(strings.Repeat("é", FunctionSourceMaxBytes/2+1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if msg := mustPanic(t, func() { Fn("big", ServiceConfig{"codeFile": big}) }); msg != "Function source code is 98296 bytes; the limit is 98295 bytes" {
		t.Fatalf("file limit message: %q", msg)
	}
}

func TestFnPanics(t *testing.T) {
	mustPanic(t, func() { Fn("f", ServiceConfig{"codeFile": ""}) })
	mustPanic(t, func() { Fn("f", ServiceConfig{"codeFile": 42}) })
	mustPanic(t, func() { Fn("f", ServiceConfig{"codeFile": "testdata/hook.ts", "start": "./app"}) })
	mustPanic(t, func() { Fn("f", ServiceConfig{"codeFile": "testdata/hook.ts", "startCommand": "./app"}) })
	mustPanic(t, func() { Fn("f", ServiceConfig{"codeFile": "testdata/hook.ts", "run": map[string]any{"command": "./app"}}) })
	mustPanic(t, func() { Fn("f", ServiceConfig{"codeFile": "testdata/hook.ts", "deploy": map[string]any{"startCommand": "./app"}}) })
	mustPanic(t, func() { Fn("f", ServiceConfig{"runtime": "bun", "source": Image("nginx")}) })
	msg := mustPanic(t, func() { Fn("f", ServiceConfig{"codeFile": "testdata/hook.ts", "runtime": "deno"}) })
	if msg != `Unknown function runtime "deno"; supported runtimes: bun.` {
		t.Fatalf("runtime message: %q", msg)
	}
	msg = mustPanic(t, func() { Fn("f", ServiceConfig{"codeFile": "testdata/missing.ts"}) })
	if !strings.HasPrefix(msg, "Function codeFile ") || !strings.Contains(msg, "testdata/missing.ts") {
		t.Fatalf("missing file message: %q", msg)
	}
	empty := filepath.Join(t.TempDir(), "empty.ts")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if msg := mustPanic(t, func() { Fn("f", ServiceConfig{"codeFile": empty}) }); !strings.HasSuffix(msg, "is empty.") {
		t.Fatalf("empty file message: %q", msg)
	}
}

func mustPanic(t *testing.T, fn func()) (message string) {
	t.Helper()
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatalf("expected a panic")
		}
		message = fmt.Sprint(recovered)
	}()
	fn()
	return ""
}
