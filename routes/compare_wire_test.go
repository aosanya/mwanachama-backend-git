package routes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/aosanya/mwanachama-backend-shared/dispatch"

	mwanachamagit "github.com/aosanya/mwanachama-backend-git"
	"github.com/aosanya/mwanachama-backend-git/routes"
)

func serveFeatureBranch(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	ctx := context.Background()
	gm := newTestManager(t)
	repo, err := gm.InitRepo(ctx, mwanachamagit.CreateRepoRequest{Name: "widgets"})
	if err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	main, err := gm.GetBranchByName(ctx, repo.ID, repo.DefaultBranch)
	if err != nil {
		t.Fatalf("GetBranchByName: %v", err)
	}
	if _, err := gm.WriteFile(ctx, mwanachamagit.WriteFileRequest{BranchID: main.ID, Path: "a.txt", Content: "one\ntwo\nthree\n"}); err != nil {
		t.Fatalf("WriteFile main: %v", err)
	}
	feature, err := gm.CreateBranch(ctx, mwanachamagit.CreateBranchRequest{RepositoryID: repo.ID, Name: "feature", FromBranchID: main.ID})
	if err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	if _, err := gm.WriteFile(ctx, mwanachamagit.WriteFileRequest{BranchID: feature.ID, Path: "a.txt", Content: "one\nTWO\nthree\n"}); err != nil {
		t.Fatalf("WriteFile feature: %v", err)
	}
	mux := http.NewServeMux()
	for _, rt := range routes.Routes(gm) {
		mux.HandleFunc(rt.Pattern(""), rt.Handler)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, repo.DefaultBranch
}

func TestTheDiffAddressComparesBranchesByNameAndShowsTheChangedLine(t *testing.T) {
	srv, main := serveFeatureBranch(t)
	query := url.Values{"repo": {"widgets"}, "from": {main}, "to": {"feature"}, "mode": {"patch"}}
	code, body := call(t, srv, "GET", "/diff?"+query.Encode(), "")
	if code != http.StatusOK {
		t.Fatalf("GET /diff: got %d, want 200; body %s", code, body)
	}
	var got struct {
		Total int `json:"total"`
		Items []struct {
			Path    string `json:"path"`
			Added   int    `json:"added"`
			Removed int    `json:"removed"`
			Patch   string `json:"patch"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode: %v; body %s", err, body)
	}
	if got.Total != 1 || len(got.Items) != 1 || got.Items[0].Path != "a.txt" || !strings.Contains(got.Items[0].Patch, "\n-two\n+TWO\n") {
		t.Fatalf("GET /diff answered %s, want a.txt with two changed to TWO", body)
	}
	if got.Items[0].Added != 1 || got.Items[0].Removed != 1 {
		t.Fatalf("GET /diff counted %+v, want one line added and one removed", got.Items[0])
	}
}

func TestTheDiffAddressRefusesAModeItDoesNotKnow(t *testing.T) {
	srv, main := serveFeatureBranch(t)
	query := url.Values{"repo": {"widgets"}, "from": {main}, "to": {"feature"}, "mode": {"bad"}}
	if code, body := call(t, srv, "GET", "/diff?"+query.Encode(), ""); code != http.StatusBadRequest {
		t.Fatalf("GET /diff with mode=bad: got %d, want 400; body %s", code, body)
	}
}

func TestTheDiffToolOffersEveryFieldOfACompare(t *testing.T) {
	s, err := routes.Table.Spec()
	if err != nil {
		t.Fatalf("Spec: %v", err)
	}
	tools, err := dispatch.Tools(s, dispatch.Deps{Manager: newTestManager(t), Errors: routes.Sentinels})
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	for _, tool := range tools {
		if tool.Action != "git.commit.diff" {
			continue
		}
		var schema struct {
			Properties map[string]any `json:"properties"`
		}
		if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
			t.Fatalf("schema: %v", err)
		}
		for _, field := range []string{"repo", "from", "to", "mode", "path", "base", "limit", "offset"} {
			if _, ok := schema.Properties[field]; !ok {
				t.Fatalf("the diff tool has no %q field: %s", field, tool.InputSchema)
			}
		}
		return
	}
	t.Fatalf("no tool carries the action git.commit.diff")
}
