package guard

import "testing"

func TestPushDestinationsAreMatchedBeforeGitRuns(t *testing.T) {
	const rules = `{"git":{"push":{"allow":[{"remote":"up*","branch":"run/*"}],"deny":[{"remote":"*","branch":"run/private/*"}]}}}`
	const unresolved = "Refused by the guard: unresolvable: push destination."
	for _, test := range []struct {
		name, command, refusal string
	}{
		{"allowed refspec", "git push upstream HEAD:refs/heads/run/job", ""},
		{"destination overrides source", "git push upstream refs/heads/run/job:refs/heads/main", "Refused by the guard: git.push.allow lacks upstream main, in rules @ abcdef1."},
		{"remote must match", "git push origin HEAD:refs/heads/run/job", "Refused by the guard: git.push.allow lacks origin run/job, in rules @ abcdef1."},
		{"deny overrides allow in sh -c", "sh -c 'git push upstream HEAD:refs/heads/run/private/job'", "Refused by the guard: git.push.deny * run/private/*, in rules @ abcdef1."},
		{"remote from a variable", `git push "$REMOTE" HEAD:refs/heads/run/job`, unresolved},
		{"branch from a variable", `git push upstream HEAD:refs/heads/"$BRANCH"`, unresolved},
		{"git -c", "git -c color.ui=never push -u upstream HEAD:refs/heads/run/job", ""},
		{"git -c alias", "git -c alias.ship=push ship upstream HEAD:refs/heads/main", "Refused by the guard: git.push.allow lacks upstream main, in rules @ abcdef1."},
		{"all branches", "git push --all upstream", unresolved},
		{"mirror", "git push --mirror upstream", unresolved},
		{"implicit upstream", "git push", unresolved},
		{"implicit branch", "git push upstream", unresolved},
		{"unqualified destination", "git push upstream HEAD:run/job", unresolved},
		{"literal local path", "git push ../upstream HEAD:refs/heads/run/job", unresolved},
		{"wildcard refspec", "git push upstream 'refs/heads/*:refs/heads/run/*'", unresolved},
		{"one of several destinations denied", "git push upstream HEAD:refs/heads/run/job HEAD:refs/heads/run/private/job", "Refused by the guard: git.push.deny * run/private/*, in rules @ abcdef1."},
		{"push option value", "git push -o flag upstream HEAD:refs/heads/run/job", ""},
		{"alternate repository option", "git push --repo=origin upstream HEAD:refs/heads/run/job", unresolved},
	} {
		t.Run(test.name, func(t *testing.T) {
			checker, _ := aChecker(aSet("rules", "abcdef1", rules))
			if test.refusal == "" {
				allowed(t, checker, aShellCall(test.command))
			} else {
				refusedAs(t, checker, aShellCall(test.command), test.refusal)
			}
		})
	}
}

func TestPushDestinationResolutionAppliesWithAnySet(t *testing.T) {
	checker, _ := aChecker(aSet("rules", "abcdef1", `{}`))
	refusedAs(t, checker, aShellCall("git push"), "Refused by the guard: unresolvable: push destination.")

	unguarded, _ := aChecker()
	allowed(t, unguarded, aShellCall("git push"))
}

func TestPushDestinationIsUnresolvableWithCommandScopedRemoteOrURLConfig(t *testing.T) {
	const rules = `{"git":{"push":{"allow":[{"remote":"origin","branch":"run/*"}]}}}`
	const unresolved = "Refused by the guard: unresolvable: push destination."
	const push = "push origin HEAD:refs/heads/run/job"
	for _, test := range []struct {
		name, command string
	}{
		{"git -c push URL", "git -c remote.origin.pushurl=/other " + push},
		{"git -c remote URL", "git -c remote.origin.url=/other " + push},
		{"git -c URL rewrite", "git -c url./other.pushInsteadOf=/original " + push},
		{"git --config-env", "git --config-env=Remote.origin.URL=DESTINATION " + push},
		{"GIT_CONFIG_KEY", "GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=remote.origin.pushurl GIT_CONFIG_VALUE_0=/other git " + push},
		{"GIT_CONFIG_PARAMETERS", `GIT_CONFIG_PARAMETERS="'color.ui=never' 'url./other.pushInsteadOf'='/original'" git ` + push},
		{"git shell alias", `git -c remote.origin.pushurl=/other -c 'alias.ship=!git ` + push + `' ship`},
	} {
		t.Run(test.name, func(t *testing.T) {
			checker, _ := aChecker(aSet("rules", "abcdef1", rules))
			refusedAs(t, checker, aShellCall(test.command), unresolved)
		})
	}

	t.Run("with an empty rule set", func(t *testing.T) {
		checker, _ := aChecker(aSet("rules", "abcdef1", `{}`))
		refusedAs(t, checker, aShellCall("git -c remote.origin.url=/other "+push), unresolved)
	})
	t.Run("with no rule sets", func(t *testing.T) {
		checker, _ := aChecker()
		allowed(t, checker, aShellCall("git -c remote.origin.url=/other "+push))
	})
	t.Run("with a command other than push", func(t *testing.T) {
		checker, _ := aChecker(aSet("rules", "abcdef1", rules))
		allowed(t, checker, aShellCall("git -c remote.origin.url=/other status"))
	})
}

func TestPushDestinationsMustPassEverySet(t *testing.T) {
	checker, _ := aChecker(
		aSet("floor", "abcdef1", `{"git":{"push":{"deny":[{"remote":"*","branch":"main"}]}}}`),
		aSet("stage", "abcdef2", `{"git":{"push":{"allow":[{"remote":"origin","branch":"*"}]}}}`),
	)
	refusedAs(t, checker, aShellCall("git push origin HEAD:refs/heads/main"),
		"Refused by the guard: git.push.deny * main, in floor @ abcdef1.")
	allowed(t, checker, aShellCall("git push origin HEAD:refs/heads/run/job"))
}

func TestTheGitPushActionStillDeniesAnAllowedDestination(t *testing.T) {
	checker, _ := aChecker(aSet("rules", "abcdef1", `{"git":{"deny":["push"],"push":{"allow":[{"remote":"*","branch":"*"}]}}}`))
	refusedAs(t, checker, aShellCall("git push origin HEAD:refs/heads/run/job"),
		"Refused by the guard: git.deny push, in rules @ abcdef1.")
}
