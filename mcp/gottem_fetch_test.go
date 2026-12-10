package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/MikkoParkkola/trvl/internal/scraper"
)

func TestGottemFetchPublicPage(t *testing.T) {
	t.Setenv(smartToolModeEnv, "core")
	t.Setenv("TRVL_HOTEL_RENDER_CONFIG", "/data/routes.toml")
	old := gottemFetchFunc
	t.Cleanup(func() { gottemFetchFunc = old })
	reqs := 0
	gottemFetchFunc = func(_ *scraper.Client, _ context.Context, req scraper.Request) (scraper.Report, error) {
		reqs++
		if req.URL != "https://trips.example.com/paris/trains?day=1" || req.Expect != "auto" || req.RequireJS || req.AllowSameOriginRedirect || len(req.RequiredMarkers) != 0 {
			t.Fatalf("unexpected request %+v", req)
		}
		body := "<title>Rail &amp; bus</title><style>hide</style><h1>Train times</h1><p>Paris <em>to</em> Lyon</p><script>hide</script><a href='../fares'>View <b>fares</b></a><a href='/fares'>Again</a><a href='javascript:void(0)'>Skip</a><a href='https://127.0.0.1/'>Skip</a><a href='/a?sid=private'>Skip</a><div hidden>hide</div>"
		status := 200
		return scraper.Report{ContentType: "text/html", ContentOrigin: "rendered_html", Content: &body, HTTPStatus: &status}, nil
	}
	text, result, failed := callTool(t, NewServer(), "gottem_fetch", map[string]any{"url": "https://trips.example.com/paris/trains?day=1#schedule"})
	if failed || reqs != 1 || result["status"] != "ok" || result["content_origin"] != "rendered_html" || result["http_status"] != float64(200) || result["title"] != "Rail & bus" || result["truncated"] != false {
		t.Fatalf("unexpected result %+v %s", result, text)
	}
	if content := argString(result, "content"); !strings.Contains(content, "Train times\nParis to Lyon") || strings.Contains(content, "hide") {
		t.Fatalf("unreadable page text %q", content)
	}
	links, _ := result["links"].([]any)
	if len(links) != 1 {
		t.Fatalf("unexpected links %+v", links)
	}
	link := links[0].(map[string]any)
	if link["url"] != "https://trips.example.com/fares" || link["label"] != "View fares" {
		t.Fatalf("link %+v", link)
	}
}

func TestGottemFetchRejectsInvalidInput(t *testing.T) {
	t.Setenv(smartToolModeEnv, "core")
	old := gottemFetchFunc
	t.Cleanup(func() { gottemFetchFunc = old })
	gottemFetchFunc = func(*scraper.Client, context.Context, scraper.Request) (scraper.Report, error) {
		t.Error("invalid input reached Gottem")
		return scraper.Report{}, errors.New("unexpected call")
	}
	s := NewServer()
	const valid = "https://trips.example.com/a"
	for _, args := range []map[string]any{
		{}, {"url": "http://trips.example.com/a"}, {"url": "https://127.0.0.1/a"}, {"url": "https://[::1]/a"},
		{"url": "https://site.local/a"}, {"url": "https://trips.example.com:8080/"}, {"url": "https://private@trips.example.com/a"},
		{"url": valid + "?access_token=private"}, {"url": valid + "?api%5Fkey=private"}, {"url": valid + "?sessionid=private"},
		{"url": valid, "require_js": "yes"}, {"url": valid, "headers": map[string]any{"Authorization": "private"}},
		{"url": valid, "routes": []string{"one"}}, {"url": valid, "body": "private"},
	} {
		text, _, failed := callTool(t, s, "gottem_fetch", args)
		if !failed || strings.Contains(text, "=private") {
			t.Fatalf("accepted invalid arguments or echoed sensitive input: %s", text)
		}
	}
}

func TestGottemFetchJSON(t *testing.T) {
	old := gottemFetchFunc
	t.Cleanup(func() { gottemFetchFunc = old })
	gottemFetchFunc = func(_ *scraper.Client, _ context.Context, req scraper.Request) (scraper.Report, error) {
		if !req.RequireJS {
			t.Error("ignored require_js")
		}
		body := " [  ] "
		return scraper.Report{ContentType: "application/json", ContentOrigin: "source", Content: &body}, nil
	}
	_, data, err := handleGottemFetch(context.Background(), map[string]any{"url": "https://tickets.example.com/fares", "require_js": true}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if reply := data.(map[string]any); reply["status"] != "ok" || reply["content"] != "[]" || reply["content_type"] != "application/json" {
		t.Fatalf("empty JSON page %+v", reply)
	}
}

func TestGottemFetchBudget(t *testing.T) {
	old := gottemFetchFunc
	t.Cleanup(func() { gottemFetchFunc = old })
	gottemFetchFunc = func(*scraper.Client, context.Context, scraper.Request) (scraper.Report, error) {
		body := "<h1>Заголовок</h1><p>" + strings.Repeat("á🚅& 東京", 20000) + "</p>"
		return scraper.Report{ContentType: "text/html", Content: &body}, nil
	}
	blocks, data, err := handleGottemFetch(context.Background(), map[string]any{"url": "https://tickets.example.com/fares"}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	reply := data.(map[string]any)
	content := argString(reply, "content")
	encoded, err := json.Marshal(ToolCallResult{Content: blocks, StructuredContent: data})
	if err != nil || len(encoded) >= replyBudget || reply["truncated"] != true || !strings.HasPrefix(content, "Заголовок") || !utf8.ValidString(content) || strings.ContainsRune(content, utf8.RuneError) {
		t.Fatalf("len=%d truncated=%v error=%v", len(encoded), reply["truncated"], err)
	}
}

func TestGottemFetchProviderFailure(t *testing.T) {
	old := gottemFetchFunc
	t.Cleanup(func() { gottemFetchFunc = old })
	for _, code := range []string{"quota_exhausted", "access_denied", "domain_blocked", "timeout", "no_readable_content"} {
		gottemFetchFunc = func(*scraper.Client, context.Context, scraper.Request) (scraper.Report, error) {
			if code == "no_readable_content" {
				body := "<div></div><script>private</script>"
				return scraper.Report{ContentType: "text/html", Content: &body}, nil
			}
			return scraper.Report{Error: &scraper.Diagnostic{Message: "private"}}, &scraper.Error{Code: code}
		}
		_, data, err := handleGottemFetch(context.Background(), map[string]any{"url": "https://tickets.example.com/fares"}, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		reply := data.(map[string]any)
		if reply["status"] != "error" || reply["error"] != code || strings.Contains(argString(reply, "message"), "private") || reply["content"] != nil {
			t.Fatalf("failure %+v", reply)
		}
	}
}
