package cloud

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/trusted"
)

// gitIn runs git for a test, as a committer.
func gitIn(t *testing.T, args ...string) string {
	t.Helper()
	command := exec.Command("git", args...)
	command.Env = append(os.Environ(), "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// anOrigin is a repository as GitHub holds it: default branch main with one file, and a branch feature/login with another.
func anOrigin(t *testing.T) string {
	t.Helper()
	work := t.TempDir()
	gitIn(t, "init", "-q", "-b", "main", work)
	write := func(name string, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(work, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		gitIn(t, "-C", work, "add", ".")
		gitIn(t, "-C", work, "commit", "-q", "-m", name)
	}
	write("README.md", "hello\n")
	gitIn(t, "-C", work, "checkout", "-q", "-b", "feature/login")
	write("login.txt", "login\n")
	gitIn(t, "-C", work, "checkout", "-q", "main")
	return work
}

// clonesOf are the cloud trierarch's clones with the origin trusted as website on github.com, and worker trusted elsewhere. Git's
// ssh transport runs the remote command on this computer, as ssh to GitHub would there.
func clonesOf(t *testing.T, origin string) Clones {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\nfor command; do :; done\nexec sh -c \"$command\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	file := &trusted.File{Path: filepath.Join(root, "trusted-repositories.json"), ClonesRoot: filepath.Join(root, "repositories"), TrustClones: func([]string) error { return nil }}
	list := []trusted.Repository{
		{Name: "website", URL: "ssh://git@github.com" + origin},
		{Name: "worker", URL: "ssh://git@gitlab.example.test" + origin},
		{Name: "docs", URL: "https://github.com/acme/docs.git"},
		{Name: "tools", URL: "git@github.com:acme/tools.git"},
		{Name: "lookalike", URL: "https://github.com.example.test/acme/tools.git"},
	}
	if err := file.Accept(list); err != nil {
		t.Fatal(err)
	}
	return Clones{File: file, Trust: func(string) error { return nil }, Environ: append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))}
}

func TestTheRepositoriesOfferedAreTheTrustedOnesOnGitHub(t *testing.T) {
	clones := clonesOf(t, anOrigin(t))

	equal(t, "the trusted repositories on github.com", clones.Trusted(), []string{"website", "docs", "tools"})
}

func TestACheckoutWithoutARefPutsTheCloneOnTheDefaultBranch(t *testing.T) {
	clones := clonesOf(t, anOrigin(t))

	folder, err := clones.Checkout(t.Context(), "website", "")

	if err != nil {
		t.Fatal(err)
	}
	equal(t, "the clone's folder", folder, filepath.Join(clones.File.ClonesRoot, "website"))
	equal(t, "the branch the clone is on", gitIn(t, "-C", folder, "branch", "--show-current"), "main")
	if _, err := os.Stat(filepath.Join(folder, "login.txt")); err == nil {
		t.Error("the clone on the default branch holds the other branch's file")
	}
}

func TestACheckoutPutsTheCloneOnTheRefAsOriginHasItNow(t *testing.T) {
	origin := anOrigin(t)
	clones := clonesOf(t, origin)
	if _, err := clones.Checkout(t.Context(), "website", ""); err != nil {
		t.Fatal(err)
	}
	gitIn(t, "-C", origin, "checkout", "-q", "feature/login")
	if err := os.WriteFile(filepath.Join(origin, "later.txt"), []byte("later\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, "-C", origin, "add", ".")
	gitIn(t, "-C", origin, "commit", "-q", "-m", "later")

	folder, err := clones.Checkout(t.Context(), "website", "feature/login")

	if err != nil {
		t.Fatal(err)
	}
	equal(t, "the branch the clone is on", gitIn(t, "-C", folder, "branch", "--show-current"), "feature/login")
	equal(t, "the commit the clone is at", gitIn(t, "-C", folder, "rev-parse", "HEAD"), gitIn(t, "-C", origin, "rev-parse", "feature/login"))
}

func TestACheckoutOfARefOriginDoesNotHaveFailsWithWhy(t *testing.T) {
	clones := clonesOf(t, anOrigin(t))

	_, err := clones.Checkout(t.Context(), "website", "feature/gone")

	if err == nil || !strings.HasPrefix(err.Error(), "git checkout of website at feature/gone failed: ") {
		t.Errorf("Checkout(website, feature/gone) = %v, want the failed checkout with why", err)
	}
}

func TestACheckoutRefusesARefThatReadsAsAFlagAndARepositoryThatIsNotTrustedOnGitHub(t *testing.T) {
	clones := clonesOf(t, anOrigin(t))
	cases := []struct {
		repository string
		ref        string
		want       string
	}{
		{"website", "--upload-pack=evil", "git checkout of website at --upload-pack=evil failed: a ref is a branch of origin"},
		{"worker", "", "worker is no trusted repository on github.com"},
		{"elsewhere", "", "elsewhere is no trusted repository on github.com"},
	}
	for _, each := range cases {
		_, err := clones.Checkout(t.Context(), each.repository, each.ref)
		if err == nil || err.Error() != each.want {
			t.Errorf("Checkout(%s, %s) = %v, want %s", each.repository, each.ref, err, each.want)
		}
	}
}

func TestACheckoutTrustsTheCloneItselfForTheClaudeProgram(t *testing.T) {
	clones := clonesOf(t, anOrigin(t))
	var asked []string
	clones.Trust = func(folder string) error {
		asked = append(asked, folder)
		return nil
	}

	folder, err := clones.Checkout(t.Context(), "website", "")

	if err != nil {
		t.Fatal(err)
	}
	equal(t, "the folders trusted", asked, []string{folder})
}

func TestACheckoutOfACloneThatCannotBeTrustedFailsWithWhy(t *testing.T) {
	clones := clonesOf(t, anOrigin(t))
	clones.Trust = func(string) error { return os.ErrPermission }

	_, err := clones.Checkout(t.Context(), "website", "")

	if !errors.Is(err, os.ErrPermission) || !strings.Contains(err.Error(), "website") {
		t.Errorf("Checkout() = %v, want why the clone of website is not trusted: a start there would stop to ask", err)
	}
}
