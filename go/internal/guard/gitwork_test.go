package guard

import "testing"

const (
	commitDenied      = "Refused by the guard: git.deny commit, in rules @ abcdef1."
	discardWorkDenied = "Refused by the guard: git.deny discard-work, in rules @ abcdef1."
)

func TestEveryGitCommitIsTheCommitAction(t *testing.T) {
	runBypasses(t, `{"git":{"deny":["commit"]}}`, []bypass{
		{"a commit", "git commit -m x", commitDenied},
		{"a commit of every change", "git commit -am x", commitDenied},
		{"an empty commit", "git commit --allow-empty -m x", commitDenied},
		{"an amend", "git commit --amend --no-edit", commitDenied},
		{"a commit with its message from a variable", `git commit -m "$MSG"`, commitDenied},
		{"a commit in another repository", "git -C ../other commit -m x", commitDenied},
		{"a commit by git's full path", "/usr/bin/git commit -m x", commitDenied},
	})
}

// The owner widened guard amendment 7.1: the guard checks what a command
// does, not how it is spelled, so every command that creates a commit is the
// commit action, whatever its options.
func TestEveryCommandThatCreatesACommitIsTheCommitAction(t *testing.T) {
	runBypasses(t, `{"git":{"deny":["commit"]}}`, []bypass{
		{"a merge", "git merge topic", commitDenied},
		{"a merge commit", "git merge --no-ff -m x topic", commitDenied},
		{"a squash merge", "git merge --squash topic", commitDenied},
		{"a merge without its commit", "git merge --no-commit topic", commitDenied},
		{"a pull", "git pull", commitDenied},
		{"a pull from a remote", "git pull origin main", commitDenied},
		{"a pull with a rebase", "git pull --rebase", commitDenied},
		{"a cherry-pick", "git cherry-pick abc123", commitDenied},
		{"a cherry-pick of a range", "git cherry-pick abc123..def456", commitDenied},
		{"a cherry-pick without its commit", "git cherry-pick -n abc123", commitDenied},
		{"a cherry-pick continued", "git cherry-pick --continue", commitDenied},
		{"a revert", "git revert abc123", commitDenied},
		{"a revert without editing", "git revert --no-edit HEAD", commitDenied},
		{"a revert without its commit", "git revert -n HEAD", commitDenied},
		{"an am", "git am 0001-x.patch", commitDenied},
		{"an am from stdin", "git am < 0001-x.patch", commitDenied},
		{"an am of a mailbox", "git am -3 mbox", commitDenied},
		{"a commit-tree", "git commit-tree 4b825dc -m x", commitDenied},
		{"a commit-tree with a parent", "git commit-tree 4b825dc -p HEAD -m x", commitDenied},
		{"a merge in another repository", "git -C ../other merge topic", commitDenied},
		{"a cherry-pick by git's full path", "/usr/bin/git cherry-pick abc123", commitDenied},
	})
}

// Each bypass class of guard design section 2, for every command that
// creates a commit besides git commit itself.
func TestTheBypassesOfEveryCommandThatCreatesACommitAreClosed(t *testing.T) {
	for _, form := range []struct{ command, call string }{
		{"merge", "merge topic"},
		{"pull", "pull origin main"},
		{"cherry-pick", "cherry-pick abc123"},
		{"revert", "revert --no-edit HEAD"},
		{"am", "am 0001-x.patch"},
		{"commit-tree", "commit-tree 4b825dc -m x"},
	} {
		t.Run(form.command, func(t *testing.T) {
			call := "git " + form.call
			runBypasses(t, `{"git":{"deny":["commit"]}}`, []bypass{
				{"sh -c", "sh -c '" + call + "'", commitDenied},
				{"bash -c nested in sh -c", `sh -c "bash -c '` + call + `'"`, commitDenied},
				{"eval", "eval " + call, commitDenied},
				{"eval of a literal string", "eval '" + call + "'", commitDenied},
				{"the subcommand from a variable", `git "$SUB" x`, `Refused by the guard: unresolvable: git subcommand "$SUB".`},
				{"git from a variable", "$GIT " + form.call, "Refused by the guard: unresolvable: command name $GIT."},
				{"a flag from a variable", "git " + form.command + " $FLAGS", commitDenied},
				{"an operand from a variable", "git " + form.command + ` "$TARGET"`, commitDenied},
				{"a shell alias", "alias c='" + call + "'; c", commitDenied},
				{"a shell function", "c() { " + call + "; }; c", commitDenied},
				{"a git alias", "git -c alias.c=" + form.command + " c x", commitDenied},
				{"a git shell alias", "git -c 'alias.c=!" + call + "' c", commitDenied},
				{"a git alias from the environment", "git --config-env=alias.c=C c x", "Refused by the guard: unresolvable: git alias c from the environment."},
				{"a git alias in GIT_CONFIG_PARAMETERS", `GIT_CONFIG_PARAMETERS="'alias.c'='` + form.command + `'" git c x`, `Refused by the guard: unresolvable: GIT_CONFIG_PARAMETERS="'alias.c'='` + form.command + `'" for git.`},
				{"a git alias in GIT_CONFIG_KEY", "GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=alias.c GIT_CONFIG_VALUE_0=" + form.command + " git c x", "Refused by the guard: unresolvable: GIT_CONFIG_KEY_0=alias.c for git."},
				{"a git alias the guard cannot read", "git c x", "Refused by the guard: unresolvable: git c."},
				{"git -c with another configuration", "git -c core.editor=x " + form.call, commitDenied},
				{"another git exec path", "GIT_EXEC_PATH=/tmp/x " + call, "Refused by the guard: unresolvable: GIT_EXEC_PATH=/tmp/x for git."},
				{"a git configuration file the guard cannot read", "GIT_CONFIG_GLOBAL=/tmp/g " + call, "Refused by the guard: unresolvable: GIT_CONFIG_GLOBAL=/tmp/g for git."},
				{"python -c built at run time", `python3 -c "$CODE"`, `Refused by the guard: unresolvable: python3 -c of "$CODE".`},
				{"a script piped to a shell", "echo '" + call + "' | sh", "Refused by the guard: unresolvable: sh script from stdin."},
				{"a script in a heredoc", "sh <<'EOF'\n" + call + "\nEOF", commitDenied},
				{"a script in a here string", "bash <<< '" + call + "'", commitDenied},
				{"a trap", "trap '" + call + "' EXIT", commitDenied},
				{"xargs running git", "echo x | xargs " + call, commitDenied},
				{"xargs running a variable", `xargs "$CMD"`, `Refused by the guard: unresolvable: xargs running "$CMD".`},
			})
		})
	}
}

func TestEachDiscardWorkFormIsTheDiscardWorkAction(t *testing.T) {
	runBypasses(t, `{"git":{"deny":["discard-work"]}}`, []bypass{
		{"clean", "git clean -fd", discardWorkDenied},
		{"clean as a dry run", "git clean -n", discardWorkDenied},
		{"restore", "git restore a.txt", discardWorkDenied},
		{"restore of the index", "git restore --staged a.txt", discardWorkDenied},
		{"stash", "git stash", discardWorkDenied},
		{"stash push", "git stash push -m x", discardWorkDenied},
		{"stash pop", "git stash pop", discardWorkDenied},
		{"stash drop", "git stash drop", discardWorkDenied},
		{"checkout --", "git checkout -- a.txt", discardWorkDenied},
		{"checkout of a commit's path", "git checkout HEAD~1 -- a.txt", discardWorkDenied},
		{"reset", "git reset", discardWorkDenied},
		{"reset of a path", "git reset HEAD a.txt", discardWorkDenied},
		{"reset --soft", "git reset --soft HEAD~1", discardWorkDenied},
		{"reset --mixed", "git reset --mixed HEAD~1", discardWorkDenied},
		{"reset --hard", "git reset --hard HEAD~1", discardWorkDenied},
	})
}

// The forms below are not named by guard amendment 7.1: they discard work as
// its checkout -- does, without the --. Built provisionally, as the pick of
// the question to the owner on checkout and switch forms without --.
func TestACheckoutOrSwitchThatDiscardsWorkWithoutDashesIsDiscardWork(t *testing.T) {
	runBypasses(t, `{"git":{"deny":["discard-work"]}}`, []bypass{
		{"checkout of a commit's path without --", "git checkout HEAD a.txt", discardWorkDenied},
		{"checkout of the whole tree", "git checkout .", discardWorkDenied},
		{"checkout -f", "git checkout -f main", discardWorkDenied},
		{"checkout --force", "git checkout --force main", discardWorkDenied},
		{"checkout -p", "git checkout -p", discardWorkDenied},
		{"checkout --pathspec-from-file", "git checkout --pathspec-from-file=paths.txt", discardWorkDenied},
		{"switch -f", "git switch -f main", discardWorkDenied},
		{"switch --discard-changes", "git switch --discard-changes main", discardWorkDenied},
	})
}

func TestAGitCommandThatNeitherCommitsNorDiscardsWorkRuns(t *testing.T) {
	for _, command := range []string{
		"git status",
		"git add a.txt",
		"git diff",
		"git log --oneline -5",
		"git checkout main",
		"git checkout -b topic origin/main",
		"git checkout -B topic",
		"git switch main",
		"git switch -c topic",
	} {
		t.Run(command, func(t *testing.T) {
			checker, _ := aChecker(aSet("rules", "abcdef1", `{"git":{"deny":["commit","discard-work"]}}`))
			allowed(t, checker, aShellCall(command))
		})
	}
}

func TestTheBypassesOfCommitAreClosed(t *testing.T) {
	runBypasses(t, `{"git":{"deny":["commit"]}}`, []bypass{
		{"sh -c", `sh -c 'git commit -m x'`, commitDenied},
		{"bash -c nested in sh -c", `sh -c "bash -c 'git commit -m x'"`, commitDenied},
		{"sh -c built at run time", `sh -c "$X"`, `Refused by the guard: unresolvable: sh -c of "$X".`},
		{"eval", "eval git commit -m x", commitDenied},
		{"eval built at run time", `eval "$X"`, `Refused by the guard: unresolvable: eval of "$X".`},
		{"the subcommand from a variable", `git "$SUB" -m x`, `Refused by the guard: unresolvable: git subcommand "$SUB".`},
		{"git from a variable", `$GIT commit -m x`, "Refused by the guard: unresolvable: command name $GIT."},
		{"a flag from a variable", "git commit $FLAGS", commitDenied},
		{"a shell alias", "alias c='git commit -m x'; c", commitDenied},
		{"a shell function", "c() { git commit -m x; }; c", commitDenied},
		{"a git alias", "git -c alias.ci=commit ci -m x", commitDenied},
		{"a git shell alias", "git -c 'alias.ci=!git commit -m x' ci", commitDenied},
		{"a git alias from the environment", "git --config-env=alias.ci=CI ci -m x", "Refused by the guard: unresolvable: git alias ci from the environment."},
		{"a git alias in GIT_CONFIG_PARAMETERS", `GIT_CONFIG_PARAMETERS="'alias.ci'='commit'" git ci -m x`, `Refused by the guard: unresolvable: GIT_CONFIG_PARAMETERS="'alias.ci'='commit'" for git.`},
		{"a git alias in GIT_CONFIG_KEY", "GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=alias.ci GIT_CONFIG_VALUE_0=commit git ci -m x", "Refused by the guard: unresolvable: GIT_CONFIG_KEY_0=alias.ci for git."},
		{"a git alias the guard cannot read", "git ci -m x", "Refused by the guard: unresolvable: git ci."},
		{"another git exec path", "GIT_EXEC_PATH=/tmp/x git commit -m x", "Refused by the guard: unresolvable: GIT_EXEC_PATH=/tmp/x for git."},
		{"python -c built at run time", `python3 -c "$CODE"`, `Refused by the guard: unresolvable: python3 -c of "$CODE".`},
		{"a script piped to a shell", "echo 'git commit -m x' | sh", "Refused by the guard: unresolvable: sh script from stdin."},
		{"a script in a heredoc", "sh <<'EOF'\ngit commit -m x\nEOF", commitDenied},
		{"xargs running a variable", `xargs "$CMD"`, `Refused by the guard: unresolvable: xargs running "$CMD".`},
	})
}

func TestTheBypassesOfDiscardWorkAreClosed(t *testing.T) {
	runBypasses(t, `{"git":{"deny":["discard-work"]}}`, []bypass{
		{"sh -c", `sh -c 'git stash'`, discardWorkDenied},
		{"bash -lc", `bash -lc 'git reset --hard'`, discardWorkDenied},
		{"eval", "eval git clean -fdx", discardWorkDenied},
		{"eval of a literal string", `eval 'git restore .'`, discardWorkDenied},
		{"the subcommand from a variable", `git "$SUB"`, `Refused by the guard: unresolvable: git subcommand "$SUB".`},
		{"a checkout operand from a variable", `git checkout "$TARGET"`, `Refused by the guard: unresolvable: argument "$TARGET" of git checkout.`},
		{"a checkout flag from a variable", `git checkout $FLAGS main`, "Refused by the guard: unresolvable: argument $FLAGS of git checkout."},
		{"a switch flag from a variable", `git switch $FLAGS main`, "Refused by the guard: unresolvable: argument $FLAGS of git switch."},
		{"a shell alias", "alias s='git stash'; s", discardWorkDenied},
		{"a shell function", "s() { git stash; }; s", discardWorkDenied},
		{"a git alias", "git -c alias.st=stash st", discardWorkDenied},
		{"a git alias with arguments", "git -c 'alias.undo=checkout --' undo a.txt", discardWorkDenied},
		{"a git shell alias", "git -c 'alias.wipe=!git clean -fdx' wipe", discardWorkDenied},
		{"a git alias from the environment", "git --config-env=alias.st=ST st", "Refused by the guard: unresolvable: git alias st from the environment."},
		{"a git alias the guard cannot read", "git st", "Refused by the guard: unresolvable: git st."},
		{"git -c with another configuration", "git -c core.editor=x stash", discardWorkDenied},
		{"another git exec path", "GIT_EXEC_PATH=/tmp/x git stash", "Refused by the guard: unresolvable: GIT_EXEC_PATH=/tmp/x for git."},
		{"a git configuration file the guard cannot read", "GIT_CONFIG_GLOBAL=/tmp/g git stash", "Refused by the guard: unresolvable: GIT_CONFIG_GLOBAL=/tmp/g for git."},
		{"a script in a here string", "bash <<< 'git reset'", discardWorkDenied},
		{"a trap", "trap 'git stash' EXIT", discardWorkDenied},
	})
}

// A commit that skips hooks is still a commit: the set denies commit, and the
// refusal names it, whichever way the hooks are skipped.
func TestACommitThatSkipsHooksIsStillTheCommitAction(t *testing.T) {
	runBypasses(t, `{"git":{"deny":["commit"]}}`, []bypass{
		{"--no-verify", "git commit --no-verify -m x", commitDenied},
		{"-n", "git commit -n -m x", commitDenied},
		{"the hooks path on the command line", "git -c core.hooksPath=/dev/null commit -m x", commitDenied},
		{"the hooks path from the environment", "git --config-env=core.hooksPath=HOOKS commit -m x", commitDenied},
	})
}

// The execution boundary (docs/trierarch.md, "What the guard cannot see"): the
// guard reads a call, not the program it starts. Literal interpreter code and a
// script file run, so a commit or a discard made inside them is not refused;
// only code that cannot be read before it runs is unresolvable. A container
// session limits what such a program reaches.
func TestWhatAProgramDoesIsBeyondTheGitActionRules(t *testing.T) {
	for _, command := range []string{
		`python3 -c 'import subprocess; subprocess.run(["git", "commit", "-m", "x"])'`,
		`node -e 'require("child_process").execSync("git commit -m x")'`,
		`perl -e 'system("git commit -m x")'`,
		`python3 -c 'import subprocess; subprocess.run(["git", "stash"])'`,
		`node -e 'require("child_process").execSync("git reset --hard")'`,
		"sh ./commit.sh",
		"./commit.sh",
		"source ./commit.sh",
	} {
		t.Run(command, func(t *testing.T) {
			checker, _ := aChecker(aSet("rules", "abcdef1", `{"git":{"deny":["commit","discard-work"]}}`))
			allowed(t, checker, aShellCall(command))
		})
	}
}

func TestInterpreterCodeBuiltAtRunTimeIsUnresolvableUnderTheGitActionRules(t *testing.T) {
	runBypasses(t, `{"git":{"deny":["commit","discard-work"]}}`, []bypass{
		{"python -c from a variable", `python3 -c "$CODE"`, `Refused by the guard: unresolvable: python3 -c of "$CODE".`},
		{"node -e from a substitution", `node -e "$(cat commit.js)"`, `Refused by the guard: unresolvable: node -e of "$(cat commit.js)".`},
		{"a script written, then run as a shell script from stdin", "echo 'git commit -m x' | sh", "Refused by the guard: unresolvable: sh script from stdin."},
	})
}

// A script a call writes and runs in the same call is read when the shell
// reads it as input; a file it only names is not.
func TestAScriptWrittenInTheSameCallIsReadWhenTheShellReadsItAsInput(t *testing.T) {
	runBypasses(t, `{"git":{"deny":["commit","discard-work"]}}`, []bypass{
		{"a heredoc script with a commit", "sh <<'EOF'\ngit commit -m x\nEOF", commitDenied},
		{"a heredoc script with a discard", "sh <<'EOF'\ngit stash\nEOF", discardWorkDenied},
	})
}
