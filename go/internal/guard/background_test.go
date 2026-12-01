package guard

import "testing"

const noBackground = `{"background":{"deny":true}}`

const backgroundRefusal = "Refused by the guard: background.deny, in no-background @ abcdef1."

func TestABackgroundDenyRefusesEachFormThatStartsABackgroundProcess(t *testing.T) {
	commands := []string{
		"sleep 100 &",
		"npm run dev &",
		"sleep 1 & echo ok",
		"echo ok; sleep 100 &",
		"(sleep 100 &)",
		"{ sleep 100 & }",
		"if true; then sleep 100 & fi",
		"sh -c 'sleep 100 &'",
		"echo $(sleep 100 &)",
		"nohup sleep 100",
		"/usr/bin/nohup sleep 100",
		"echo ok | nohup cat",
		"setsid sleep 100",
		"setsid -f sleep 100",
		"sleep 100 & disown",
		"disown -h %1",
		"true && nohup sleep 100",
		"sudo nohup sleep 100",
		"sh -c 'nohup sleep 100'",
		"eval 'setsid sleep 100'",
		"coproc sleep 100",
		"alias bg='nohup sleep 100'; bg",
		"alias bg='sleep 100 &'; bg",
		"alias bg='setsid sleep 100'",
		"alias bg='sleep 100 &'",
		"alias a=b; alias bg='nohup sleep 100'",
		"sh -c \"alias bg='nohup sleep 100'; bg\"",
	}
	for _, command := range commands {
		t.Run(command, func(t *testing.T) {
			checker, _ := aChecker(aSet("no-background", "abcdef1", noBackground))
			refusedAs(t, checker, aShellCall(command), backgroundRefusal)
		})
	}
}

func TestABackgroundDenyRefusesAStandaloneDisown(t *testing.T) {
	for _, command := range []string{"disown", "disown -h %1", "disown -a"} {
		checker, _ := aChecker(aSet("no-background", "abcdef1", noBackground))
		refusedAs(t, checker, aShellCall(command), backgroundRefusal)
	}
}

func TestABackgroundDenyRefusesAnAliasThatCannotBeResolved(t *testing.T) {
	checker, _ := aChecker(aSet("no-background", "abcdef1", noBackground))
	refusedAs(t, checker, aShellCall(`alias bg="$X"`), "Refused by the guard: unresolvable: alias bg=\"$X\".")
}

func TestAnAliasWithoutABackgroundStartRunsUnderABackgroundDeny(t *testing.T) {
	checker, _ := aChecker(aSet("no-background", "abcdef1", noBackground))
	for _, command := range []string{"alias ll='ls -l'; ll", "alias nohup", "alias", "alias gs='git status'"} {
		allowed(t, checker, aShellCall(command))
	}
}

func TestABackgroundDenyRefusesTheHarnessBackgroundFlag(t *testing.T) {
	checker, _ := aChecker(aSet("no-background", "abcdef1", noBackground))

	refusedAs(t, checker, aCall("Bash", map[string]any{"command": "npm test", "run_in_background": true}), backgroundRefusal)
	refusedAs(t, checker, aCall("Agent", map[string]any{"prompt": "x", "run_in_background": true}), backgroundRefusal)
	allowed(t, checker, aCall("Bash", map[string]any{"command": "npm test", "run_in_background": false}))
	allowed(t, checker, aCall("Bash", map[string]any{"command": "npm test"}))
}

func TestACallWithoutABackgroundStartRunsUnderABackgroundDeny(t *testing.T) {
	checker, _ := aChecker(aSet("no-background", "abcdef1", noBackground))

	for _, command := range []string{"npm test", "a && b", "echo '&'", "echo nohup setsid disown", "ls 2>&1", "cat a &> b.txt", "git log --grep=disown"} {
		allowed(t, checker, aShellCall(command))
	}
}

func TestASetWithoutABackgroundDenyAllowsEachForm(t *testing.T) {
	for _, rules := range []string{`{}`, `{"background":{}}`, `{"background":{"deny":false}}`, `{"commands":{"deny":[{"command":"curl"}]}}`} {
		checker, _ := aChecker(aSet("other", "abcdef1", rules))
		allowed(t, checker, aShellCall("sleep 100 &"))
		allowed(t, checker, aShellCall("nohup sleep 100"))
		allowed(t, checker, aShellCall("setsid sleep 100"))
		allowed(t, checker, aShellCall("sleep 1 & disown"))
		allowed(t, checker, aShellCall("disown"))
		allowed(t, checker, aShellCall("disown -h %1"))
		allowed(t, checker, aShellCall("alias bg='nohup sleep 100'; bg"))
		allowed(t, checker, aCall("Bash", map[string]any{"command": "npm test", "run_in_background": true}))
	}
}

func TestOnlyTheSetThatDeniesRefusesABackgroundStart(t *testing.T) {
	checker, _ := aChecker(aSet("other", "1111111", `{}`), aSet("no-background", "abcdef1", noBackground))

	refusedAs(t, checker, aShellCall("sleep 100 &"), backgroundRefusal)
}
