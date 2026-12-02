package plugin

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Question is the permission question passed to the plugin's ask script.
type Question struct{ Title, Context, Rule, Model string }

var questionMessageID = regexp.MustCompile(`message (msg_[0-9a-z]{26})`)

var questionID = regexp.MustCompile(`question ([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})`)

// AskQuestion asks through the plugin, with context on stdin rather than argv.
func (p Plugin) AskQuestion(ctx context.Context, folder string, q Question) (string, string, error) {
	text, err := p.permissionScript(ctx, folder, "aeolus-ask.sh", q.Context, "ask", "--title", q.Title, "--context-stdin", "--option", "Allow once", "Allow this action once.", "--option", "Allow for this session", "Allow the session rule: "+q.Rule, "--option", "Deny", "Refuse this action.", "--pick", "3", "nothing runs without your yes", "--model", q.Model)
	match := questionID.FindStringSubmatch(text)
	if len(match) != 2 {
		if err != nil {
			return "", "", err
		}
		return "", "", errors.New("permission question script returned no question id")
	}
	message := questionMessageID.FindStringSubmatch(text)
	if len(message) != 2 {
		return match[1], "", err
	}
	return match[1], message[1], err
}

// WithdrawQuestion withdraws through the plugin, which remembers the recipient.
func (p Plugin) WithdrawQuestion(ctx context.Context, folder, id, model string) error {
	_, err := p.permissionScript(ctx, folder, "aeolus-ask.sh", "", "withdraw", id, "--model", model)
	return err
}

// PermissionContext reads the current handed task through the plugin only.
func (p Plugin) PermissionContext(ctx context.Context, folder string) (string, error) {
	return p.permissionScript(ctx, folder, "aeolus-push.sh", "", "permission-context")
}

func (p Plugin) permissionScript(ctx context.Context, folder, script, input string, args ...string) (string, error) {
	p, err := p.resolve()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "bash", append([]string{filepath.Join(p.Root, "scripts", script)}, args...)...)
	command.Dir = folder
	command.Env = append(os.Environ(), "AEOLUS_FOLDER="+folder, "AEOLUS_DATA="+p.Data, "AEOLUS_CREWS="+p.Crews, "AEOLUS_HARNESS=claude-code")
	command.Stdin = strings.NewReader(input)
	command.WaitDelay = time.Second
	out, err := command.Output()
	if err != nil {
		return string(out), errors.New("permission plugin script failed: " + script)
	}
	return string(out), nil
}

// ApprovalReply receives the next answer into the plugin's store without handing a prompt (approval path 4.3).
func (p Plugin) ApprovalReply(ctx context.Context, folder string, otherQuestions ...string) (string, error) {
	return p.permissionScript(ctx, folder, "aeolus-push.sh", "", append([]string{"approval-receive"}, otherQuestions...)...)
}

// FinishApprovalReply acknowledges an answer and takes it before hand-over or leaves it for ordinary hand-over.
func (p Plugin) FinishApprovalReply(ctx context.Context, folder, id string, take bool) error {
	action := "keep"
	if take {
		action = "take"
	}
	_, err := p.permissionScript(ctx, folder, "aeolus-push.sh", "", "approval-finish", id, action)
	return err
}

// ApprovalQuestion is an approval request as the plugin's ask script sends it (approval path 4.1).
type ApprovalQuestion struct {
	// ID is the question's uuid: a retry asks under the same one, with the same key.
	ID, Title, Context string
	// OwnerID is the direct owner's ship it goes to.
	OwnerID string
	// Approval is the approval field, a JSON object.
	Approval string
	Model    string
}

// AskApproval asks the owner with the fixed options and the pick deny, the context on stdin, and answers the question's message id.
func (p Plugin) AskApproval(ctx context.Context, folder string, q ApprovalQuestion) (string, error) {
	selector := `{"kind":"ship","shipId":"` + q.OwnerID + `"}`
	text, err := p.permissionScript(ctx, folder, "aeolus-ask.sh", q.Context, "ask", "--id", q.ID, "--selector", selector, "--approval", q.Approval,
		"--title", q.Title, "--context-stdin",
		"--option", "Allow once", "This exact action, one time.",
		"--option", "Allow for this session", "This exact action, as often as the ship needs it, until it is released.",
		"--option", "Deny", "Nothing runs.",
		"--pick", "3", "Nothing runs without your yes.",
		"--model", q.Model)
	if err != nil {
		return "", err
	}
	message := questionMessageID.FindStringSubmatch(text)
	if len(message) != 2 {
		return "", errors.New("approval question script named no message")
	}
	return message[1], nil
}

// TellLine tells the idle session one line of the trierarch's own through the plugin, which marks its turn busy, and answers the line to
// type; false while the turn is not idle.
func (p Plugin) TellLine(folder string, line string) (string, bool) {
	printed, err := p.run("aeolus-push.sh", folder, line, "tell")
	told := strings.TrimSpace(printed)
	return told, err == nil && told != ""
}
