package cloud

import (
	"fmt"
	"net/url"
	"strings"
	"unicode/utf16"
)

// reasonMaxLength is how long the reason on a request given back may be, in the UTF-16 units the fleet counts.
const reasonMaxLength = 200

// The reasons on a request given back, one line each.
const (
	reasonAnotherHarness = "a cloud session is crewed only for a request that names harness " + Harness
	reasonWorkspace      = "a cloud session starts on one GitHub repository of the trusted list, without sub-repositories"
	reasonNotRegistered  = "the cloud session did not register within 10 minutes"
)

// The reasons the harness is not offered, as the report names them.
const (
	notOfferedSwitchedOff = "switched off in its configuration"
	notOfferedNotSignedIn = "not signed in to claude.ai"
)

func reasonNotSignedIn(cloudTrierarch string) string {
	return "not signed in to claude.ai on " + cloudTrierarch
}

func reasonSwitchedOff(cloudTrierarch string) string {
	return "switched off in the configuration of " + cloudTrierarch
}

func reasonStartRefused(times int, lastLine string) string {
	return fmt.Sprintf("Claude Code cloud refused the start %d times: %s", times, lastLine)
}

// reasonCrewFailed is the reason of a crew that failed before a start was asked, as a machine's trierarch gives it (aeolus-fleet#827).
func reasonCrewFailed(times int, failure error) string {
	return fmt.Sprintf("crew failed %d times: %v", times, failure)
}

// cut is the text cut to the length, counted as the fleet counts it.
func cut(text string, length int) string {
	units := utf16.Encode([]rune(text))
	if len(units) <= length {
		return text
	}
	return string(utf16.Decode(units[:length]))
}

// crewLine is the line that crews a ship from a cloud session: the plugin's hook takes it, and where no hook ran it is the
// plugin's crew command. It holds the secret, so it is given on standard input only and never logged.
func crewLine(fleetURL string, shipID string, secret string, squadron string) string {
	words := []string{"/aeolus-fleet:crew", fleetURL, shipID, secret}
	if squadron != "" {
		words = append(words, squadron)
	}
	return strings.Join(append(words, "--wake-by", "trierarch"), " ")
}

// firstMessage is the first message into a new cloud session: the crew line, an empty line, then the request's first prompt as
// it wrote it, when it has one.
func firstMessage(line string, firstPrompt string) string {
	if firstPrompt == "" {
		return line
	}
	return line + "\n\n" + firstPrompt
}

// notRegisteredMessage is what a ship's owner is told when its cloud session did not register in time.
func notRegisteredMessage(cloudTrierarch string, ship string, link string, fleetURL string) string {
	if link == "" {
		link = "not known"
	}
	return fmt.Sprintf("%s: %s was not crewed on Claude Code cloud: its session did not register within 10 minutes. Session: %s. Check that the cloud environment's setup script installs the aeolus-fleet plugin and that its network access allows %s. The request is given back.", cloudTrierarch, ship, link, hostOf(fleetURL))
}

// hostOf is the fleet's host, as a cloud environment's network access names it.
func hostOf(fleetURL string) string {
	parsed, err := url.Parse(fleetURL)
	if err != nil || parsed.Host == "" {
		return fleetURL
	}
	return parsed.Host
}
