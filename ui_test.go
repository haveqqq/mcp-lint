package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func uiHandlerFor(t *testing.T, home, appdata, project string) http.Handler {
	t.Helper()
	rules, err := LoadRules("")
	if err != nil {
		t.Fatal(err)
	}
	return newUIHandler(fixtureEnv(home, appdata, project), rules)
}

func doRequest(t *testing.T, h http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(method, path, nil))
	return rr
}

func TestUIIndexServesPage(t *testing.T) {
	h := uiHandlerFor(t, "testdata/home", "testdata/appdata", "testdata/project")
	rr := doRequest(t, h, "GET", "/")
	if rr.Code != 200 {
		t.Fatalf("index status = %d", rr.Code)
	}
	body := rr.Body.String()
	if !strings.Contains(rr.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("content-type = %q", rr.Header().Get("Content-Type"))
	}
	for _, want := range []string{`id="i18n-zh"`, `id="i18n-en"`, `id="search"`, `id="lang-toggle"`, `id="chips"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("page missing %s", want)
		}
	}
}

// /api/scan and /api/audit must be the same data the CLI produces, not a copy.
func TestUIAPISharesCoreLogic(t *testing.T) {
	env := fixtureEnv("testdata/home", "testdata/appdata", "testdata/project")
	h := uiHandlerFor(t, env.Home, env.AppData, env.Cwd)
	rules, err := LoadRules("")
	if err != nil {
		t.Fatal(err)
	}

	rr := doRequest(t, h, "GET", "/api/scan")
	if rr.Code != 200 {
		t.Fatalf("/api/scan status = %d", rr.Code)
	}
	var scan ScanResult
	if err := json.Unmarshal(rr.Body.Bytes(), &scan); err != nil {
		t.Fatalf("/api/scan not JSON: %v", err)
	}
	if want := Scan(env); !reflect.DeepEqual(scan, want) {
		t.Fatalf("/api/scan differs from Scan(); got %+v", scan.Clients)
	}

	rr = doRequest(t, h, "GET", "/api/audit")
	if rr.Code != 200 {
		t.Fatalf("/api/audit status = %d", rr.Code)
	}
	var audits []ServerAudit
	if err := json.Unmarshal(rr.Body.Bytes(), &audits); err != nil {
		t.Fatalf("/api/audit not JSON: %v", err)
	}
	if want := Audit(Scan(env), rules); !reflect.DeepEqual(audits, want) {
		t.Fatalf("/api/audit differs from Audit()")
	}

	rr = doRequest(t, h, "GET", "/api/report")
	if rr.Code != 200 {
		t.Fatalf("/api/report status = %d", rr.Code)
	}
	if !strings.Contains(rr.Header().Get("Content-Type"), "markdown") {
		t.Fatalf("/api/report content-type = %q", rr.Header().Get("Content-Type"))
	}
	if want := RenderMarkdown(Scan(env), Audit(Scan(env), rules)); rr.Body.String() != want {
		t.Fatal("/api/report does not match RenderMarkdown()")
	}
}

func TestUIRefreshAndMethodGuard(t *testing.T) {
	h := uiHandlerFor(t, "testdata/home", "testdata/appdata", "testdata/project")
	for _, method := range []string{"GET", "POST"} {
		rr := doRequest(t, h, method, "/api/refresh")
		if rr.Code != 200 {
			t.Fatalf("%s /api/refresh status = %d", method, rr.Code)
		}
		var scan ScanResult
		if err := json.Unmarshal(rr.Body.Bytes(), &scan); err != nil {
			t.Fatalf("%s /api/refresh not JSON: %v", method, err)
		}
		if len(scan.Clients) == 0 {
			t.Fatalf("%s /api/refresh returned no clients", method)
		}
	}
	if rr := doRequest(t, h, "POST", "/api/scan"); rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /api/scan status = %d, want 405", rr.Code)
	}
	if rr := doRequest(t, h, "GET", "/api/scan"); rr.Code != 200 {
		t.Fatalf("GET /api/scan status = %d", rr.Code)
	}
	if rr := doRequest(t, h, "GET", "/api/nope"); rr.Code != http.StatusNotFound {
		t.Fatalf("unknown api status = %d, want 404", rr.Code)
	}
}

func TestUIBrokenConfigsDegrade(t *testing.T) {
	h := uiHandlerFor(t, "testdata/home_broken", "testdata/home_broken/AppData/Roaming", "testdata/home_broken")
	rr := doRequest(t, h, "GET", "/api/scan")
	if rr.Code != 200 {
		t.Fatalf("broken /api/scan status = %d", rr.Code)
	}
	var scan ScanResult
	if err := json.Unmarshal(rr.Body.Bytes(), &scan); err != nil {
		t.Fatal(err)
	}
	sawParseError := false
	for _, c := range scan.Clients {
		if c.Status == StatusParseError {
			sawParseError = true
			if c.Error == "" {
				t.Fatal("parse_error without reason")
			}
		}
	}
	if !sawParseError {
		t.Fatal("no parse_error surfaced for broken fixtures")
	}

	if rr := doRequest(t, h, "GET", "/api/audit"); rr.Code != 200 {
		t.Fatalf("broken /api/audit status = %d", rr.Code)
	}
	rr = doRequest(t, h, "GET", "/api/report")
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), "parse_error") {
		t.Fatalf("broken /api/report = %d", rr.Code)
	}
}

func TestUINoSecretLeak(t *testing.T) {
	h := uiHandlerFor(t, "testdata/home", "testdata/appdata", "testdata/project")
	for _, path := range []string{"/api/scan", "/api/audit", "/api/report"} {
		body := doRequest(t, h, "GET", path).Body.String()
		for _, secret := range []string{"cursor-secret-value", "pi-secret-value", "ccgui-secret-value"} {
			if strings.Contains(body, secret) {
				t.Fatalf("%s leaked %q", path, secret)
			}
		}
	}
}

func TestUIValidateOptions(t *testing.T) {
	opts, ok := parseUIOptions(nil, io.Discard)
	if !ok {
		t.Fatal("defaults should parse")
	}
	if opts.Host != "127.0.0.1" || opts.Port != 8790 {
		t.Fatalf("defaults = %+v, want 127.0.0.1:8790", opts)
	}
	for _, host := range []string{"127.0.0.1", "localhost", "::1", ""} {
		if err := validateUIOptions(uiOptions{Host: host, Port: 8790}); err != nil {
			t.Fatalf("host %q rejected: %v", host, err)
		}
	}
	if err := validateUIOptions(uiOptions{Host: "0.0.0.0", Port: 8790}); err == nil {
		t.Fatal("0.0.0.0 must be rejected (loopback only)")
	}
	if err := validateUIOptions(uiOptions{Host: "192.168.1.10", Port: 8790}); err == nil {
		t.Fatal("LAN host must be rejected")
	}
	for _, port := range []int{0, -1, 70000} {
		if err := validateUIOptions(uiOptions{Host: "127.0.0.1", Port: port}); err == nil {
			t.Fatalf("port %d must be rejected", port)
		}
	}
	if _, ok := parseUIOptions([]string{"--port", "not-a-number"}, io.Discard); ok {
		t.Fatal("non-numeric port must fail parsing")
	}
}

var i18nRe = regexp.MustCompile(`(?s)<script type="application/json" id="i18n-(zh|en)">(.*?)</script>`)

func TestUII18nKeyParity(t *testing.T) {
	matches := i18nRe.FindAllStringSubmatch(string(uiHTML), -1)
	if len(matches) != 2 {
		t.Fatalf("found %d i18n tables in ui.html, want 2", len(matches))
	}
	tables := map[string]map[string]string{}
	for _, m := range matches {
		var table map[string]string
		if err := json.Unmarshal([]byte(m[2]), &table); err != nil {
			t.Fatalf("i18n-%s is not strict JSON: %v", m[1], err)
		}
		tables[m[1]] = table
	}
	zh, en := tables["zh"], tables["en"]
	if len(zh) == 0 {
		t.Fatal("empty zh table")
	}
	for k := range zh {
		if _, ok := en[k]; !ok {
			t.Fatalf("key %q missing from en table", k)
		}
		if strings.TrimSpace(zh[k]) == "" {
			t.Fatalf("key %q has empty zh text", k)
		}
		if strings.TrimSpace(en[k]) == "" {
			t.Fatalf("key %q has empty en text", k)
		}
	}
	for k := range en {
		if _, ok := zh[k]; !ok {
			t.Fatalf("key %q missing from zh table", k)
		}
	}
	for _, want := range []string{"app.title", "app.search", "app.refresh", "app.report", "cap.fs.read", "cap.unknown", "status.not_found", "status.parse_error", "risk.high", "evidence.title", "demo.badge", "demo.hint"} {
		if _, ok := zh[want]; !ok {
			t.Fatalf("missing required i18n key %q", want)
		}
	}
}
