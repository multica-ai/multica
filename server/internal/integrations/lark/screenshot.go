package lark

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
)

const (
	screenshotWindow = 2 * time.Minute
	maxScreenshots   = 5
	screenshotNotice = "未能获取全部上下文图片，请直接回复图片或将图片和说明一起转发。"
)

// Use the unfiltered history so an intervening message (including a bot
// card) cannot disappear and make an unrelated image look adjacent.
func (e *inboundEnricher) includeScreenshots(ctx context.Context, creds InstallationCredentials, msg *InboundMessage, quoted, recent []LarkMessage, fullPage, fetchFailed bool) []LarkMessage {
	if msg.ParentID == "" || (msg.MessageType != "text" && msg.MessageType != "post") ||
		strings.TrimSpace(msg.Body) == "" || msg.ForceFreshSession || engine.IsHelpCommand(msg.CommandBody) {
		return recent
	}
	if cmd, ok := engine.ParseIssueCommand(msg.CommandBody); ok && cmd.Title == "" {
		return recent
	}
	if len(quoted) != 1 {
		msg.ScreenshotUnavailable = fetchFailed && len(quoted) == 0
		return recent
	}
	report := quoted[0]
	if report.MessageID != msg.ParentID || report.Deleted || report.SenderType != "user" || report.SenderID == "" ||
		report.ThreadID != msg.ThreadID || !isTextReport(report) {
		return recent
	}
	if fetchFailed {
		msg.ScreenshotUnavailable = true
		return recent
	}
	at, trigger := parseLarkMillis(report.CreateTime), parseLarkMillis(msg.CreateTime)
	if at <= 0 || trigger <= at {
		return recent
	}
	index := reportIndex(report, recent)
	missing := index < 0 && !slices.ContainsFunc(recent, func(m LarkMessage) bool { return m.MessageID == report.MessageID })
	clipped := fullPage && touchesPageStart(recent, index)
	if !missing && !clipped {
		if index < 0 {
			msg.ScreenshotUnavailable = true
		} else {
			msg.ScreenshotIDs, msg.ScreenshotUnavailable = selectScreenshots(recent, index, trigger)
		}
		return recent
	}
	// A busy group can push the report or preceding images off the page.
	// Stay under the original deadline and bring back only selected images.
	lookup := *e
	lookup.recentContextSize = larkListMessagesMaxPageSize
	anchor := *msg
	if msg.ThreadID == "" && trigger-at > screenshotWindow.Milliseconds() {
		anchor.CreateTime = strconv.FormatInt(at+screenshotWindow.Milliseconds()+999, 10)
	}
	if ctx.Err() != nil {
		msg.ScreenshotUnavailable = true
		return recent
	}
	window, full, err := lookup.fetchRecentItems(ctx, creds, anchor)
	index = reportIndex(report, window)
	if err != nil || index < 0 {
		msg.ScreenshotUnavailable = true
		return recent
	}
	if full && touchesPageStart(window, index) {
		// Do not assign an unanchored run to the newer report.
		window = window[index:]
		index = 0
		msg.ScreenshotUnavailable = true
	}
	ids, unavailable := selectScreenshots(window, index, trigger)
	msg.ScreenshotIDs = ids
	msg.ScreenshotUnavailable = msg.ScreenshotUnavailable || unavailable
	for _, item := range window {
		if !slices.Contains(msg.ScreenshotIDs, item.MessageID) {
			continue
		}
		existing := slices.IndexFunc(recent, func(m LarkMessage) bool { return m.MessageID == item.MessageID })
		if existing < 0 {
			recent = append(recent, item)
		} else {
			recent[existing] = item
		}
	}
	slices.SortStableFunc(recent, func(a, b LarkMessage) int {
		return cmp.Compare(parseLarkMillis(a.CreateTime), parseLarkMillis(b.CreateTime))
	})
	return recent
}

func touchesPageStart(items []LarkMessage, index int) bool {
	if index < 0 {
		return false
	}
	report := items[index]
	for _, m := range items[:index] {
		if m.MessageType != "image" || m.SenderID != report.SenderID || m.SenderType != "user" || m.ThreadID != report.ThreadID || m.Deleted || m.ParentID != "" {
			return false
		}
	}
	return true
}

func selectScreenshots(recent []LarkMessage, index int, trigger int64) ([]string, bool) {
	report := recent[index]
	at := parseLarkMillis(report.CreateTime)
	type candidate struct {
		id       string
		distance int64
	}
	var candidates []candidate
	unavailable := false
	for _, step := range []int{-1, 1} {
		adjacent := true
		for i := index + step; i >= 0 && i < len(recent); i += step {
			item := recent[i]
			sent := parseLarkMillis(item.CreateTime)
			distance := (sent - at) * int64(step)
			if sent >= trigger {
				break
			}
			sameAuthor := item.SenderType == "user" && item.SenderID == report.SenderID && item.ThreadID == report.ThreadID
			if sameAuthor && (item.MessageType == "text" || item.MessageType == "post") {
				// A run following an earlier report belongs to that report.
				if step < 0 && parseLarkMillis(recent[i+1].CreateTime)-sent <= screenshotWindow.Milliseconds() {
					candidates = nil
				}
				break
			}
			if distance > screenshotWindow.Milliseconds() {
				break
			}
			if !sameAuthor || item.Deleted || item.MessageType != "image" || ambiguousTime(recent, i) || (item.ParentID != "" && (step < 0 || item.ParentID != report.MessageID)) {
				if step < 0 {
					break
				}
				adjacent = false
				continue
			}
			if !adjacent && item.ParentID != report.MessageID {
				continue
			}
			if len(currentMediaResources(InboundMessage{MessageType: item.MessageType, Content: item.Content})) == 0 {
				unavailable = true
				continue
			}
			candidates = append(candidates, candidate{item.MessageID, distance})
		}
	}
	slices.SortStableFunc(candidates, func(a, b candidate) int { return cmp.Compare(a.distance, b.distance) })
	var ids []string
	for _, c := range candidates[:min(maxScreenshots, len(candidates))] {
		ids = append(ids, c.id)
	}
	return ids, unavailable
}

func ambiguousTime(items []LarkMessage, i int) bool {
	at := parseLarkMillis(items[i].CreateTime)
	return (i > 0 && parseLarkMillis(items[i-1].CreateTime) == at) || (i+1 < len(items) && parseLarkMillis(items[i+1].CreateTime) == at)
}

func isTextReport(report LarkMessage) bool {
	if report.MessageType == "text" {
		return true
	}
	if report.MessageType != "post" || strings.TrimSpace(flattenPostContent(report.Content)) == "" {
		return false
	}
	return len(mediaResourcesFromPost(InboundMessage{MessageID: report.MessageID, Content: report.Content})) == 0
}

func reportIndex(report LarkMessage, recent []LarkMessage) int {
	index := -1
	seen := make(map[string]bool, len(recent))
	for i, item := range recent {
		if item.MessageID == "" || seen[item.MessageID] || parseLarkMillis(item.CreateTime) <= 0 {
			return -1
		}
		seen[item.MessageID] = true
		if item.MessageID == report.MessageID {
			index = i
		}
	}
	if index < 0 {
		return -1
	}
	m := recent[index]
	if m.Deleted || m.MessageType != report.MessageType || m.SenderType != report.SenderType ||
		m.SenderID != report.SenderID || m.ThreadID != report.ThreadID || m.CreateTime != report.CreateTime ||
		ambiguousTime(recent, index) {
		return -1
	}

	return index
}
