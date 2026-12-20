package mcp

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestProjectHeaderInjected(t *testing.T) {
	prev := ProjectIdentity()
	defer SetProjectIdentity(prev)

	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get(ProjectHeader)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	SetProjectIdentity("/bound/project")
	resp, err := projectHTTPClient(2 * time.Second).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if got != "/bound/project" {
		t.Fatalf("bound project header = %q, want /bound/project", got)
	}
}

func TestNoProjectHeaderWhenUnbound(t *testing.T) {
	prev := ProjectIdentity()
	defer SetProjectIdentity(prev)

	present := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		present = r.Header.Get(ProjectHeader) != ""
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	SetProjectIdentity("")
	resp, err := projectHTTPClient(2 * time.Second).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if present {
		t.Fatal("an unbound MCP instance must not send a project header")
	}
}

func TestExplicitProjectHeaderNotOverridden(t *testing.T) {
	prev := ProjectIdentity()
	defer SetProjectIdentity(prev)

	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get(ProjectHeader)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	SetProjectIdentity("/bound/project")
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	req.Header.Set(ProjectHeader, "/explicit/project")
	resp, err := projectHTTPClient(2 * time.Second).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if got != "/explicit/project" {
		t.Fatalf("explicit header must win: got %q", got)
	}
}
