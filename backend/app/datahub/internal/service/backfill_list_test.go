package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	v1 "server/api/datahub/v1"
	"server/app/datahub/internal/biz"

	"github.com/go-kratos/kratos/v2/log"
	khttp "github.com/go-kratos/kratos/v2/transport/http"
)

type historyRepo struct {
	biz.Repo
	limit int
}

func (r *historyRepo) RecentBackfills(_ context.Context, limit int) ([]biz.BackfillJob, error) {
	r.limit = limit
	return []biz.BackfillJob{{ID: 77, Domain: "daily_basic", Status: biz.JobSuccess}}, nil
}

func TestListBackfillsHTTP(t *testing.T) {
	repo := &historyRepo{}
	s := NewDatahubService(biz.NewCollector(nil, repo, nil, nil, nil, nil, biz.Options{}, log.DefaultLogger))
	server := khttp.NewServer()
	v1.RegisterDatahubHTTPServer(server, s)
	for _, tc := range []struct {
		query       string
		code, limit int
	}{{"", 200, 10}, {"?limit=3", 200, 3}, {"?limit=100", 200, 100}, {"?limit=-1", 400, 0}, {"?limit=101", 400, 0}} {
		repo.limit = 0
		w := httptest.NewRecorder()
		server.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/datahub/backfills"+tc.query, nil))
		if w.Code != tc.code || repo.limit != tc.limit || (w.Code == 200 && !strings.Contains(w.Body.String(), "daily_basic")) {
			t.Errorf("%s: status %d, limit %d, response %s", tc.query, w.Code, repo.limit, w.Body)
		}
	}
}
