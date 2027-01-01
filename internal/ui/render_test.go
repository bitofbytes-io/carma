package ui

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestRenderer(t *testing.T) *Renderer {
	t.Helper()
	r, err := NewWithAssets(func(name string) string { return "/static/" + name + "?v=test" })
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *Renderer) renderPage(t *testing.T, page string, data PageData) string {
	t.Helper()
	var body strings.Builder
	if err := r.RenderNamed(&body, page, "base", data); err != nil {
		t.Fatalf("render %s: %v", page, err)
	}
	return body.String()
}

func (r *Renderer) renderPartial(t *testing.T, page, name string, data PageData) string {
	t.Helper()
	var body strings.Builder
	if err := r.RenderNamed(&body, page, name, data); err != nil {
		t.Fatalf("render %s/%s: %v", page, name, err)
	}
	return body.String()
}

func TestBaseTemplateHead(t *testing.T) {
	r := newTestRenderer(t)
	body := r.renderPage(t, "login", PageData{})
	if !strings.Contains(body, `<meta name="color-scheme" content="light dark">`) {
		t.Error("base template does not advertise light and dark color schemes")
	}
	assets := []string{"favicon.ico", "favicon.svg", "apple-touch-icon.png", "styles.css", "htmx.min.js", "app.js"}
	for _, name := range assets {
		if !strings.Contains(body, `="/static/`+name+`?v=test"`) {
			t.Errorf("base template does not link %s by its asset URL: %s", name, body)
		}
		if _, err := os.Stat(filepath.Join("..", "..", "static", name)); err != nil {
			t.Errorf("linked static file: %v", err)
		}
	}
	if links := strings.Count(body, `"/static/`); links != len(assets) {
		t.Errorf("base template links %d static files, want %d versioned links", links, len(assets))
	}
	if !strings.Contains(body, `rel="apple-touch-icon" href="/static/apple-touch-icon.png?v=test" sizes="180x180"`) {
		t.Error("missing 180px Apple touch icon")
	}
	ico := strings.Index(body, `rel="icon" href="/static/favicon.ico?v=test"`)
	svg := strings.Index(body, `rel="icon" href="/static/favicon.svg?v=test"`)
	if ico < 0 || svg <= ico {
		t.Error("expected the ICO fallback before the scalable favicon")
	}
}

func TestLoginTemplateRendersAuthenticationVariantsWithoutInviteOnlyFooter(t *testing.T) {
	r := newTestRenderer(t)
	tests := []struct {
		name      string
		data      PageData
		want      []string
		doNotWant []string
	}{
		{
			name: "Google sign-in",
			data: PageData{
				Error:    "This Google account is not authorized for Carma.",
				Redirect: "/vehicles/123?sort=cost&direction=desc",
			},
			want: []string{
				`<div class="error" role="alert">This Google account is not authorized for Carma.</div>`,
				`<a class="primary wide center" href="/api/auth/google?redirect=%2Fvehicles%2F123%3Fsort%3Dcost%26direction%3Ddesc">Sign in with Google</a>`,
			},
			doNotWant: []string{
				`<form method="post" action="/login">`,
				"Continue as local developer",
			},
		},
		{
			name: "development login",
			data: PageData{Development: true},
			want: []string{
				`<form method="post" action="/login"><button class="primary wide">Continue as local developer</button></form>`,
			},
			doNotWant: []string{
				"Sign in with Google",
				`/api/auth/google`,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := r.renderPage(t, "login", tt.data)
			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Errorf("missing login markup %q in %s", want, body)
				}
			}
			for _, unwanted := range append(tt.doNotWant, "Access is invite-only.", "<small>") {
				if strings.Contains(body, unwanted) {
					t.Errorf("unexpected login markup %q in %s", unwanted, body)
				}
			}
		})
	}
}

func TestDollarsFormatsCentsExactly(t *testing.T) {
	for cents, want := range map[int64]string{
		0:                "$0.00",
		5:                "$0.05",
		123450:           "$1234.50",
		-5:               "-$0.05",
		9007199254740993: "$90071992547409.93",
		math.MaxInt64:    "$92233720368547758.07",
		math.MinInt64:    "-$92233720368547758.08",
	} {
		if got := Dollars(cents); got != want {
			t.Errorf("Dollars(%d)=%q want %q", cents, got, want)
		}
	}
}
