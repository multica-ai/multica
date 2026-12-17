package daemon

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"regexp"
	"strings"
	"time"
)

const (
	shellPollMinRepeats  = 4
	shellPollMaxCommands = 64
)

var (
	shellWaitLoop = regexp.MustCompile(`\b(?:for|while|until)\s+[^;\n]+[;\n]\s*do\s+(?:sleep\s+[0-9]|grep\s+-q\s+[^;\n]+&&\s*break\b)`)
	shellSleep    = regexp.MustCompile(`\bsleep\s+[0-9]`)
	shellPIDPoll  = regexp.MustCompile(`\bps\s+-p\s+`)
	shellLogPoll  = regexp.MustCompile(`\b(?:tail|grep)\s+[^\n]+\.log\b`)
	shellPIDLine  = regexp.MustCompile(`^(?:tsc:)?\s*[0-9]+:[0-9]{2}(?::[0-9]{2})?(?:\.[0-9]+)?$`)
	shellUptime   = regexp.MustCompile(`^\s*[0-9]+:[0-9]{2}\s+up\s+.*\bload averages?:`)
	shellDateCall = regexp.MustCompile(`\bdate\s+\+%(?:T|H:%M:%S)\b`)
	shellClock    = regexp.MustCompile(`^[0-9]{2}:[0-9]{2}:[0-9]{2}$`)
	shellWork     = regexp.MustCompile(`(?:^|[;&|\n(]|\bdo\s)\s*(?:go|pnpm|npm|npx|node|vitest|tsc|make|cargo|pytest|git|kill|nohup)\s`)
	shellPollDone = regexp.MustCompile(`(?mi)^\s*(?:EXIT(?:_CODE)?\s*=\s*-?[0-9]+|tsc:\s*done|DONE)\s*$`)
)

type shellPollProgress struct {
	outputHash     uint64
	unchangedSince time.Duration
	lastResult     time.Duration
	observations   int
}

// Pi and Antigravity can implement background polling as an ordinary shell
// call. Only match delayed loops that read logs or inspect a process, leaving
// foreground builds, tests and individual log reads with the usual watchdog.
func shellPollingCommand(tool string, input map[string]any) string {
	switch strings.ToLower(tool) {
	case "bash", "run_command":
	default:
		return ""
	}
	command, _ := input["command"].(string)
	command = strings.TrimSpace(command)
	if len(command) > 8192 || shellWork.MatchString(command) ||
		!shellWaitLoop.MatchString(command) || !shellSleep.MatchString(command) ||
		(!shellPIDPoll.MatchString(command) && !shellLogPoll.MatchString(command)) {
		return ""
	}
	return command
}

type shellPollWatchdog struct {
	budget   time.Duration
	inFlight map[string]string
	progress map[string]shellPollProgress
}

func newShellPollWatchdog(budget time.Duration) *shellPollWatchdog {
	return &shellPollWatchdog{
		budget:   budget,
		inFlight: make(map[string]string),
		progress: make(map[string]shellPollProgress),
	}
}

func (p *shellPollWatchdog) observeUse(callID, tool string, input map[string]any) {
	if p.budget <= 0 || callID == "" || len(p.inFlight) >= shellPollMaxCommands {
		return
	}
	if command := shellPollingCommand(tool, input); command != "" {
		p.inFlight[callID] = command
	}
}

func (p *shellPollWatchdog) observeResult(callID, output string, now time.Duration) string {
	command, seen := p.inFlight[callID]
	if !seen {
		return ""
	}
	delete(p.inFlight, callID)
	var envelope struct {
		StructuredContent *struct {
			Output string `json:"output"`
		} `json:"structuredContent"`
	}
	if strings.HasPrefix(strings.TrimSpace(output), "{") &&
		json.Unmarshal([]byte(output), &envelope) == nil && envelope.StructuredContent != nil {
		output = envelope.StructuredContent.Output
	}
	if shellPollDone.MatchString(output) {
		delete(p.progress, command)
		return ""
	}
	h := fnv.New64a()
	pollsPID := shellPIDPoll.MatchString(command)
	printsClock := shellDateCall.MatchString(command)
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		// Discard wall-clock and process counters that the polling command
		// prints independently of the command or log it is watching.
		if line == "" || shellUptime.MatchString(line) ||
			(pollsPID && shellPIDLine.MatchString(line)) ||
			(printsClock && shellClock.MatchString(line)) {
			continue
		}
		_, _ = h.Write([]byte(line + "\n"))
	}
	hash := h.Sum64()
	prev, seen := p.progress[command]
	if !seen || prev.outputHash != hash || now-prev.lastResult > p.budget {
		if !seen && len(p.progress) >= shellPollMaxCommands {
			return ""
		}
		prev = shellPollProgress{outputHash: hash, unchangedSince: now}
	}
	prev.lastResult = now
	prev.observations++
	p.progress[command] = prev
	if prev.observations < shellPollMinRepeats || now-prev.unchangedSince < p.budget {
		return ""
	}
	return fmt.Sprintf("Stopped after %d repeated shell polls returned no new output for at least %s. Check the background command and its logs before retrying.", prev.observations, p.budget)
}
