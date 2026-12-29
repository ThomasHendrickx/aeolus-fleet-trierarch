package cloud

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/trusted"
)

// gitTimeout is how long one git command on a clone may take before it is ended and the crew fails.
const gitTimeout = 10 * time.Minute

// gitHubHost is the host a cloud session's repository is on.
const gitHubHost = "github.com"

// scpLikeHost is the host of a remote written as user@host:path.
var scpLikeHost = regexp.MustCompile(`^[^@/\s]+@([^:/\s]+):`)

// isOnGitHub is whether the URL of a trusted repository is on github.com, over https or ssh.
func isOnGitHub(remote string) bool {
	if match := scpLikeHost.FindStringSubmatch(remote); match != nil {
		return strings.EqualFold(match[1], gitHubHost)
	}
	parsed, err := url.Parse(remote)
	return err == nil && strings.EqualFold(parsed.Hostname(), gitHubHost)
}

// Clones are the cloud trierarch's own clones of the trusted repositories on github.com. A cloud session starts on the
// repository and the branch of the folder the claude program runs in, so each start checks the clone out first.
type Clones struct {
	// File is the trusted repositories as the trierarch plugin sent them last, and where their clones are.
	File *trusted.File
	// Trust accepts the claude program's trust question for a clone. The program takes the trust of a folder above for a plain
	// folder, not for a git repository, so each clone has its own.
	Trust func(folder string) error
	// Environ is the environment git runs in; the process's when nil.
	Environ []string
	// Timeout is how long one git command may take; ten minutes when zero.
	Timeout time.Duration
}

// Trusted are the names of the trusted repositories on github.com.
func (c Clones) Trusted() []string {
	names := []string{}
	for _, repository := range c.File.Current() {
		if isOnGitHub(repository.URL) {
			names = append(names, repository.Name)
		}
	}
	return names
}

// Checkout clones the repository when the computer does not have it yet, fetches origin, and puts the clone on the ref as origin
// has it now: a branch of origin, its default branch for none. The claude program trusts the clone then, as a start in a folder it
// does not trust stops to ask. It answers the clone's folder.
func (c Clones) Checkout(ctx context.Context, repository string, ref string) (string, error) {
	remote := ""
	for _, each := range c.File.Current() {
		if each.Name == repository && isOnGitHub(each.URL) {
			remote = each.URL
		}
	}
	if remote == "" {
		return "", fmt.Errorf("%s is no trusted repository on github.com", repository)
	}
	if strings.HasPrefix(ref, "-") {
		return "", fmt.Errorf("git checkout of %s at %s failed: a ref is a branch of origin", repository, ref)
	}
	folder := c.File.CloneOf(repository)
	clones := trusted.Clones{Root: c.File.ClonesRoot, URLOf: func(string) string { return remote }, Environ: c.Environ, Timeout: c.Timeout}
	if err := clones.WhenMissing(repository, folder); err != nil {
		return "", err
	}
	if _, err := c.git(ctx, folder, "fetch", "--quiet", "--prune", "origin"); err != nil {
		return "", fmt.Errorf("git fetch of %s failed: %w", repository, err)
	}
	branch := ref
	if branch == "" {
		// Origin's default branch as it is now, not as it was when the clone was made.
		if _, err := c.git(ctx, folder, "remote", "set-head", "origin", "--auto"); err != nil {
			return "", fmt.Errorf("git could not read the default branch of %s: %w", repository, err)
		}
		head, err := c.git(ctx, folder, "symbolic-ref", "--short", "refs/remotes/origin/HEAD")
		if err != nil {
			return "", fmt.Errorf("git could not read the default branch of %s: %w", repository, err)
		}
		branch = strings.TrimPrefix(head, "origin/")
	}
	if _, err := c.git(ctx, folder, "checkout", "--quiet", "--force", "-B", branch, "refs/remotes/origin/"+branch); err != nil {
		return "", fmt.Errorf("git checkout of %s at %s failed: %w", repository, branch, err)
	}
	if err := c.Trust(folder); err != nil {
		return "", fmt.Errorf("trust the clone of %s for the claude program: %w", repository, err)
	}
	return folder, nil
}

// git runs git in the clone, reaching its remote as a clone does, and answers what it printed. A failure is git's own words.
func (c Clones) git(ctx context.Context, folder string, args ...string) (string, error) {
	timeout := c.Timeout
	if timeout == 0 {
		timeout = gitTimeout
	}
	ctx, done := context.WithTimeout(ctx, timeout)
	defer done()
	command := exec.CommandContext(ctx, "git", append([]string{"-C", folder}, args...)...)
	environ := c.Environ
	if environ == nil {
		environ = os.Environ()
	}
	command.Env = trusted.GitEnvironment(environ)
	// A command past its time ends with the ssh it started, which would hold git's output open.
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error { return syscall.Kill(-command.Process.Pid, syscall.SIGKILL) }
	output, err := command.CombinedOutput()
	text := strings.TrimSpace(string(output))
	if err == nil {
		return text, nil
	}
	var exited *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return "", errors.New("timed out")
	case text == "" && errors.As(err, &exited):
		return "", fmt.Errorf("exit %d", exited.ExitCode())
	case text == "":
		return "", err
	}
	return "", errors.New(text)
}
