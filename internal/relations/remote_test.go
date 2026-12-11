package relations

import "testing"

func TestRemoteKey(t *testing.T) {
	for _, in := range []string{
		"https://gitlab.example.com/payments/deploy.git",
		"https://ci-token:secret@gitlab.example.com/payments/deploy",
		"ssh://git@gitlab.example.com/payments/deploy.git",
		"git@gitlab.example.com:payments/deploy.git",
		"gitlab.example.com/payments/deploy/",
		"GitLab.example.com/Payments/Deploy",
	} {
		if got := remoteKey(in); got != "gitlab.example.com/payments/deploy" {
			t.Errorf("remoteKey(%q) = %q", in, got)
		}
	}
	// A port stays part of the address; a local path stays as it is.
	if got := remoteKey("https://git.example.com:8443/a/b.git"); got != "git.example.com:8443/a/b" {
		t.Errorf("with a port: %q", got)
	}
	if got := remoteKey("/srv/git/billing.git"); got != "/srv/git/billing" {
		t.Errorf("a local path: %q", got)
	}
}
