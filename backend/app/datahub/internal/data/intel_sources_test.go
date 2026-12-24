package data

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"server/app/datahub/internal/biz"
)

func TestParseFeed(t *testing.T) {
	rss := `<?xml version="1.0" encoding="UTF-8"?><rss><channel>
<item><title><![CDATA[央行<b>降准</b>]]></title><link>https://x.cn/a/1</link><description>&lt;p&gt;正文&lt;/p&gt;</description>
<pubDate>Wed, 07 Oct 2026 08:00:00 +0000</pubDate><guid>g-1</guid></item></channel></rss>`
	items, err := parseFeed([]byte(rss))
	if err != nil || len(items) != 1 {
		t.Fatalf("items=%v err=%v", items, err)
	}
	it := items[0]
	if it.Title != "央行降准" || it.Content != "正文" || it.PublishTime != "2026-10-07T16:00:00+08:00" || it.SourceID != hashID("g-1") {
		t.Fatalf("bad item %+v", it)
	}

	atom := `<feed xmlns="http://www.w3.org/2005/Atom"><entry><title>A</title><id>urn:1</id>
<updated>2026-10-07T08:00:00Z</updated><link href="https://x.cn/b"/><summary>S</summary></entry></feed>`
	items, err = parseFeed([]byte(atom))
	if err != nil || len(items) != 1 || items[0].URL != "https://x.cn/b" || items[0].PublishTime != "2026-10-07T16:00:00+08:00" {
		t.Fatalf("atom items=%+v err=%v", items, err)
	}
}

func TestShTime(t *testing.T) {
	for in, want := range map[string]string{
		"2026-10-08 22:03:34:367": "2026-10-08T22:03:34+08:00",
		"2026-10-08 14:50:12":     "2026-10-08T14:50:12+08:00",
		"2026-10-08 00:00:00.000": "2026-10-08T00:00:00+08:00",
	} {
		if got := shTime(in); got != want {
			t.Fatalf("shTime(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBochaAdapterUnconfiguredAndSuccess(t *testing.T) {
	t.Setenv("BOCHA_API_KEY", "")
	ctx := context.Background()

	// 未配置密钥时应返回 UnavailableError（由流水线安静跳过）
	unconf := NewBocha("", "", []string{"A股"}, HTTPOptions{})
	if _, err := unconf.Intel(ctx, biz.KindNews, biz.IntelQuery{}); err == nil {
		t.Fatal("expected unavailable error when token missing")
	} else {
		var ue *biz.UnavailableError
		if !errors.As(err, &ue) {
			t.Fatalf("want UnavailableError, got %T: %v", err, err)
		}
	}
	// 非 news 类别返回 ErrUnsupported
	if _, err := unconf.Intel(ctx, biz.KindAnnouncement, biz.IntelQuery{}); !errors.Is(err, biz.ErrUnsupported) {
		t.Fatalf("want ErrUnsupported, got %v", err)
	}

	var gotAuth string
	var gotQueries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		var reqBody struct {
			Query string `json:"query"`
			Count int    `json:"count"`
		}
		if err := json.NewDecoder(r.Body).Decode(&reqBody); err != nil {
			http.Error(w, "invalid json: "+err.Error(), http.StatusBadRequest)
			return
		}
		gotQueries = append(gotQueries, reqBody.Query)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"webPages":{"value":[
			{"name":"<b>芯片</b>政策落地","url":"https://news.cn/1","summary":"摘要内容","datePublished":"2026-12-24T01:00:00Z"},
			{"name":"无时间快讯","url":"https://news.cn/2","snippet":"片段","datePublished":""}
		]}}}`))
	}))
	defer srv.Close()

	// 包含双引号、反斜杠、控制字符（\a/\v）及非 BMP Unicode（%q 会产出非合法 JSON 的 \a/\v/\U...）
	specialQuery := "\"AI芯片\"\\国产替代\a\v🚀"
	b := NewBocha(srv.URL, "bocha-secret", []string{specialQuery}, HTTPOptions{})
	items, err := b.Intel(ctx, biz.KindNews, biz.IntelQuery{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer bocha-secret" {
		t.Fatalf("auth header=%q", gotAuth)
	}
	if len(gotQueries) != 1 || gotQueries[0] != specialQuery {
		t.Fatalf("decoded json query=%q want %q", gotQueries, specialQuery)
	}
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2", len(items))
	}
	if items[0].Source != biz.SourceBocha || items[0].Title != "芯片政策落地" || items[0].PublishTime != "2026-12-24T09:00:00+08:00" {
		t.Fatalf("item[0]=%+v", items[0])
	}
	// 缺失发布时间保持空串，不伪造零值或当前时间
	if items[1].PublishTime != "" || items[1].Content != "片段" {
		t.Fatalf("item[1]=%+v", items[1])
	}
}

func TestSearXNGAdapterUnconfiguredAndSuccess(t *testing.T) {
	t.Setenv("SEARXNG_URL", "")
	ctx := context.Background()

	unconf := NewSearXNG("", "", []string{"宏观"}, HTTPOptions{})
	if _, err := unconf.Intel(ctx, biz.KindNews, biz.IntelQuery{}); err == nil {
		t.Fatal("expected unavailable error when url missing")
	} else {
		var ue *biz.UnavailableError
		if !errors.As(err, &ue) {
			t.Fatalf("want UnavailableError, got %T: %v", err, err)
		}
	}
	if _, err := unconf.Intel(ctx, biz.KindFlash, biz.IntelQuery{}); !errors.Is(err, biz.ErrUnsupported) {
		t.Fatalf("want ErrUnsupported, got %v", err)
	}

	var gotQuery, gotFormat, gotCat string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query().Get("q")
		gotFormat = r.URL.Query().Get("format")
		gotCat = r.URL.Query().Get("categories")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[
			{"title":"央行逆回购","url":"https://searx.local/a","content":"净投放","publishedDate":"2026-12-24T02:30:00Z"},
			{"title":"缺失时间条目","url":"https://searx.local/b","content":"正文"}
		]}`))
	}))
	defer srv.Close()

	s := NewSearXNG(srv.URL, "sx-token", []string{"央行逆回购"}, HTTPOptions{})
	items, err := s.Intel(ctx, biz.KindNews, biz.IntelQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if gotQuery != "央行逆回购" || gotFormat != "json" || gotCat != "news" {
		t.Fatalf("query=%q format=%q cat=%q", gotQuery, gotFormat, gotCat)
	}
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2", len(items))
	}
	if items[0].Source != biz.SourceSearXNG || items[0].PublishTime != "2026-12-24T10:30:00+08:00" {
		t.Fatalf("item[0]=%+v", items[0])
	}
	if items[1].PublishTime != "" {
		t.Fatalf("missing publish time must stay empty, got %q", items[1].PublishTime)
	}
}
