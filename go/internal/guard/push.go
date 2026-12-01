package guard

import (
	"regexp"
	"slices"
	"strings"
)

// A URL or a path is not a remote name. Names that would need repository
// configuration to tell apart from paths have no statically known destination.
var pushRemoteName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

var pushFlags = setOf(strings.Fields(`
	--atomic --no-atomic --dry-run --force --force-with-lease
	--force-if-includes --no-force-if-includes --no-follow-tags
	--no-verify --porcelain --progress --no-progress --quiet --set-upstream
	--signed --no-signed --thin --no-thin --verbose
`))

// pushOperands skips only options whose arity and effect on destinations are
// known. Bulk modes and options that change the repository stay unresolved.
func pushOperands(args []word) []string {
	var operands []string
	afterDashes := false
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if !arg.literal {
			return nil
		}
		if afterDashes || !strings.HasPrefix(arg.text, "-") {
			operands = append(operands, arg.text)
			continue
		}
		name, _, attached := strings.Cut(arg.text, "=")
		switch {
		case arg.text == "--":
			afterDashes = true
		case arg.text == "-o" || arg.text == "--push-option":
			if index+1 == len(args) || !args[index+1].literal {
				return nil
			}
			index++
		case strings.HasPrefix(arg.text, "-o") && !strings.HasPrefix(arg.text, "--"):
		case attached && (name == "--push-option" || name == "--force-with-lease" || name == "--signed"):
		case pushFlags[arg.text]:
		case !strings.HasPrefix(arg.text, "--") && len(arg.text) > 1 && strings.Trim(arg.text[1:], "fnquv") == "":
		default:
			return nil
		}
	}
	return operands
}

// readPushDestinations requires an explicit named remote and refspecs with
// full destination branches. A missing or unqualified destination can depend
// on upstream, remote configuration or the refs at the remote.
func readPushDestinations(args []word) []PushDestination {
	operands := pushOperands(args)
	if len(operands) < 2 || !pushRemoteName.MatchString(operands[0]) {
		return nil
	}
	var destinations []PushDestination
	for _, refspec := range operands[1:] {
		_, target, hasTarget := strings.Cut(refspec, ":")
		branch, isBranch := strings.CutPrefix(target, "refs/heads/")
		if !hasTarget || !isBranch || branch == "" || strings.ContainsAny(refspec, "*?[") || strings.Contains(target, ":") {
			return nil
		}
		destinations = append(destinations, PushDestination{Remote: operands[0], Branch: branch})
	}
	return destinations
}

func judgePush(set *Set, destinations []PushDestination) *verdict {
	rules := set.Rules.Git.Push
	for _, destination := range destinations {
		matches := func(pattern PushDestination) bool {
			return wildcard(pattern.Remote, destination.Remote) && wildcard(pattern.Branch, destination.Branch)
		}
		for _, pattern := range rules.Deny {
			if matches(pattern) {
				return &verdict{rule: "git.push.deny " + pattern.Remote + " " + pattern.Branch, set: set}
			}
		}
		if len(rules.Allow) > 0 && !slices.ContainsFunc(rules.Allow, matches) {
			return &verdict{rule: "git.push.allow lacks " + destination.Remote + " " + destination.Branch, set: set}
		}
	}
	return nil
}
