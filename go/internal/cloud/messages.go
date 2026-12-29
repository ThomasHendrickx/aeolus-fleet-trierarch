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

// reasonModelNotOffered is the reason of a model that is none of those offered, as a machine's trierarch gives it.
func reasonModelNotOffered(offered []string) string {
	return "options.model: model must be one of " + strings.Join(offered, ", ")
}

func reasonNoModelID(model string) string {
	return fmt.Sprintf("options.model: %s is no model id", model)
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

// startMessage is the first message of a new cloud session. It is a word of the claude program's command line, so it holds no
// secret: it names the ship, which is how the session is listed on claude.ai, and says that the crew line follows.
func startMessage(shipName string) string {
	return fmt.Sprintf("aeolus: this session is started to crew %s. Its crew line comes in the next message. End your turn and wait for it.", shipName)
}

// crewMessage is the message that crews a new cloud session, its second: the crew line, an empty line, then the request's first
// prompt as it wrote it, when it has one.
func crewMessage(line string, firstPrompt string) string {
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

// wakeLine is the line that wakes a cloud session for its ship: the plugin's hook hands the waiting message into the turn it
// starts. It holds no secret and no message's content.
func wakeLine(ship string) string {
	return fmt.Sprintf("aeolus: a message waits for %s. The plugin hands it into this turn. If none came in, end your turn.", ship)
}

// releaseLine is the line that tells a cloud session it crews its ship no more.
func releaseLine(ship string) string {
	return fmt.Sprintf("aeolus: %s is released and this session no longer crews it. Stop here.", ship)
}

// crashedMessage is what a ship's owner is told when its budget of new crews is spent.
func crashedMessage(cloudTrierarch string, ship string, link string) string {
	return fmt.Sprintf("%s: %s on Claude Code cloud is crashed: 5 new crews within 60 minutes did not hold. Session: %s. What it pushed is kept. Restart crews it again in a new session.", cloudTrierarch, ship, link)
}

// noNewCrewMessage is what a ship's owner is told when the fleet lets a trierarch give no new crew.
func noNewCrewMessage(cloudTrierarch string, ship string) string {
	return fmt.Sprintf("%s: %s on Claude Code cloud needs a new crew (its crew was lost, or its settings changed) and this fleet does not let a trierarch give one. Remove its crew request and make it again.", cloudTrierarch, ship)
}

// releaseReportReason is why the release report of a cloud ship lists nothing: what its session's VM held is not read.
const releaseReportReason = "the session ran on Claude Code cloud: its VM is not read"

// maskedSecret stands where a starting secret was in a line that is logged.
const maskedSecret = "[masked: the starting secret]"
