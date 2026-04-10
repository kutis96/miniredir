package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/armon/go-radix"
)

func TestParseTarget(t *testing.T) {
	raw := "https://example.com/page?param1=stuff&!param2=prioritized-original"
	rt, err := parseTarget(raw)
	if err != nil {
		t.Fatalf("parseTarget error: %v", err)
	}
	expectedURL := "https://example.com/page?param1=stuff&param2=prioritized-original"
	if rt.url.String() != expectedURL {
		t.Errorf("expected URL %q, got %q", expectedURL, rt.url.String())
	}
	if _, ok := rt.protected["param2"]; !ok {
		t.Error("protected set missing key 'param2'")
	}
}

func TestMergeWithProtected(t *testing.T) {
	targetStr := "https://example.com/page?param1=stuff&param2=prioritized-original"
	tURL, _ := url.Parse(targetStr)

	incomingVals := url.Values{}
	incomingVals.Set("param1", "client")
	incomingVals.Set("param2", "override") // should be ignored
	incomingVals.Set("param3", "new")

	protected := map[string]struct{}{"param2": {}}

	mergeWithProtected(tURL, incomingVals, protected)

	q := tURL.Query()
	if got := q.Get("param1"); got != "client" {
		t.Errorf("param1 expected 'client', got %q", got)
	}
	if got := q.Get("param2"); got != "prioritized-original" {
		t.Errorf("param2 expected 'prioritized-original', got %q", got)
	}
	if got := q.Get("param3"); got != "new" {
		t.Errorf("param3 expected 'new', got %q", got)
	}
}

func TestLoadRedirects(t *testing.T) {
	content := `
/foo https://example.com/page?param1=stuff
# comment line
/bar https://other.com/
`
	tmpFile, err := os.CreateTemp("", "redirects-*.txt")
	if err != nil {
		t.Fatalf("CreateTemp: %v", err)
	}
	defer os.Remove(tmpFile.Name())

	if _, err = tmpFile.WriteString(content); err != nil {
		t.Fatalf("WriteString: %v", err)
	}
	tmpFile.Close()

	tree, err := loadRedirects(tmpFile.Name())
	if err != nil {
		t.Fatalf("loadRedirects error: %v", err)
	}

	// Check /foo
	_, val, ok := tree.LongestPrefix("/foo")
	if !ok {
		t.Error("missing mapping for /foo")
	} else {
		rt := val.(*redirectTarget)
		expectedURL := "https://example.com/page?param1=stuff"
		if rt.url.String() != expectedURL {
			t.Errorf("expected %q, got %q", expectedURL, rt.url.String())
		}
	}

	// Check /bar
	_, val, ok = tree.LongestPrefix("/bar")
	if !ok {
		t.Error("missing mapping for /bar")
	} else {
		rt := val.(*redirectTarget)
		expectedURL := "https://other.com/"
		if rt.url.String() != expectedURL {
			t.Errorf("expected %q, got %q", expectedURL, rt.url.String())
		}
	}

	// Ensure comment and blank lines were ignored (tree size 2)
	if tree.Len() != 2 {
		t.Errorf("expected tree size 2, got %d", tree.Len())
	}
}

func TestHandlerRedirect(t *testing.T) {
	tree := radix.New()
	rt, _ := parseTarget("https://example.com/page?param1=stuff&!param2=prioritized-original")
	tree.Insert("/foo", rt)

	trieVal.Store(tree)
	pageVal.Store([]byte(default404Page))

	handler := redirectHandler()

	req := httptest.NewRequest("GET", "/foo?param1=client&param2=override", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if status := rec.Code; status != http.StatusMovedPermanently {
		t.Fatalf("expected status 301, got %d", status)
	}

	loc := rec.Header().Get("Location")
	parsedLoc, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("invalid location URL: %v", err)
	}
	q := parsedLoc.Query()
	if got := q.Get("param1"); got != "client" {
		t.Errorf("param1 expected 'client', got %q", got)
	}
	if got := q.Get("param2"); got != "prioritized-original" {
		t.Errorf("param2 expected 'prioritized-original', got %q", got)
	}
	if len(q) != 2 {
		t.Errorf("expected 2 query params, got %d", len(q))
	}
}

func TestHandlerNoMap(t *testing.T) {
	trieVal.Store(radix.New()) // empty tree
	pageVal.Store([]byte(default404Page))

	handler := redirectHandler()

	req := httptest.NewRequest("GET", "/anypath", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if status := rec.Code; status != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", status)
	}

	body := rec.Body.String()
	if !strings.Contains(body, "404") {
		t.Errorf("body does not contain '404': %q", body)
	}
}
