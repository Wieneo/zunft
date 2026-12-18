package pulls

import (
	"strings"
	"testing"

	"zunft/internal/db/dbq"
	"zunft/internal/gfm"
	"zunft/internal/githubapp"
	"zunft/internal/githubapp/githubtest"
)

// Zunft's mark moves only in a text that arrives by an edit, which GitHub mails to nobody, and
// only on github.com, which fetches the picture itself (D149).
func TestTheMarkMovesOnlyInAnEditOnGitHubCom(t *testing.T) {
	gh, err := githubtest.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app := func(server string) *githubapp.App {
		a, err := githubapp.New(githubapp.Config{AppID: gh.AppID, Key: gh.KeyPEM(), Server: server})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	public, enterprise := &Service{app: app("https://github.com")}, &Service{app: app("https://github.example.com")}
	for _, c := range []struct {
		name string
		got  bool
		want bool
	}{
		{"an edit on github.com", public.moving(true), true},
		{"a new comment on github.com", public.moving(false), false},
		{"an edit on a GitHub Enterprise server", enterprise.moving(true), false},
		{"without a GitHub App", (&Service{}).moving(true), false},
	} {
		if c.got != c.want {
			t.Errorf("%s: moving is %v", c.name, c.got)
		}
	}

	pr := dbq.PullRequest{HeadBranch: "zunft/show-cents", HeadSha: "0123456789abcdef"}
	first := checksNotice(pr, nil, gfm.AtWork("🔧", public.moving(false)))
	if !strings.HasPrefix(first, "### 🔧 Zunft is fixing the failing checks\n\n") || strings.Contains(first, "<img") {
		t.Errorf("the notice as it is first posted, and mailed:\n%s", first)
	}
	again := checksNotice(pr, nil, gfm.AtWork("🔧", public.moving(true)))
	if !strings.HasPrefix(again, `### <img src="`+gfm.Mark+`" width="24" height="24" alt="🔧"> Zunft is fixing the failing checks`+"\n\n") {
		t.Errorf("the notice when it is edited for a second failure:\n%s", again)
	}
	if got := conflictNotice(nil, gfm.AtWork("🔀", public.moving(true))); !strings.HasPrefix(got, `### <img src="`+gfm.Mark+`" width="24" height="24" alt="🔀"> Zunft is rebasing this branch`+"\n\n") {
		t.Errorf("the notice of a rebase when it is edited:\n%s", got)
	}
}
