package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
)

const (
	exportChannelTypeDirect  = "D"
	exportChannelTypeOpen    = "O"
	exportChannelTypePrivate = "P"
	exportPageSize           = 200
)

type exportUserSummary struct {
	UserID      string `json:"user_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

type exportChannelSummary struct {
	ID          string             `json:"id"`
	Type        string             `json:"type"`
	Name        string             `json:"name"`
	DisplayName string             `json:"display_name"`
	TeamID      string             `json:"team_id"`
	Counterpart *exportUserSummary `json:"counterpart,omitempty"`
}

type exportMessage struct {
	ID              string   `json:"id"`
	CreatedAt       string   `json:"created_at"`
	CreatedAtUnixMs int64    `json:"created_at_unix_ms"`
	UserID          string   `json:"user_id"`
	Username        string   `json:"username"`
	DisplayName     string   `json:"display_name"`
	RootID          string   `json:"root_id,omitempty"`
	Type            string   `json:"type,omitempty"`
	Message         string   `json:"message"`
	FileIDs         []string `json:"file_ids,omitempty"`
}

type exportPayload struct {
	ExportedAt   string               `json:"exported_at"`
	RequestedBy  string               `json:"requested_by_user_id"`
	RangeWeeks   int                  `json:"range_weeks"`
	From         string               `json:"from"`
	To           string               `json:"to"`
	MessageCount int                  `json:"message_count"`
	Channel      exportChannelSummary `json:"channel"`
	Messages     []exportMessage      `json:"messages"`
}

func (p *Plugin) HandleExportSettings(w http.ResponseWriter, _ *http.Request) {
	p.writeJSON(w, http.StatusOK, p.getConfiguration().exportSettings())
}

func (p *Plugin) HandleExportDownload(w http.ResponseWriter, r *http.Request) {
	userID := strings.TrimSpace(r.Header.Get("Mattermost-User-ID"))
	settings := p.getConfiguration().exportSettings()
	if !settings.Enabled {
		http.Error(w, "Chat export is disabled by the administrator.", http.StatusForbidden)
		return
	}

	channelID := strings.TrimSpace(r.URL.Query().Get("channel_id"))
	if channelID == "" {
		http.Error(w, "channel_id is required.", http.StatusBadRequest)
		return
	}

	weeks, err := parseWeeks(r.URL.Query().Get("weeks"), settings.DefaultWeeks, settings.MaxWeeks)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	rawFormat := strings.TrimSpace(r.URL.Query().Get("format"))
	format := normalizeExportFormat(rawFormat)
	if rawFormat == "" {
		format = settings.DefaultFormat
	} else if format == "" {
		http.Error(w, fmt.Sprintf("Unsupported export format %q.", rawFormat), http.StatusBadRequest)
		return
	}
	if !containsFormat(settings.AllowedFormats, format) {
		http.Error(w, fmt.Sprintf("Unsupported export format %q.", format), http.StatusBadRequest)
		return
	}

	channel, appErr := p.API.GetChannel(channelID)
	if appErr != nil || channel == nil {
		p.writeAppError(w, appErr, http.StatusNotFound, "Unable to load the requested channel.")
		return
	}

	if err := p.authorizeExport(userID, channel); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}

	payload, err := p.buildExportPayload(channel, userID, weeks)
	if err != nil {
		p.API.LogError("Failed to build export payload", "channel_id", channelID, "user_id", userID, "error", err.Error())
		http.Error(w, "Failed to build the export file.", http.StatusInternalServerError)
		return
	}

	fileContent, contentType, err := renderExportPayload(payload, format)
	if err != nil {
		p.API.LogError("Failed to render export payload", "channel_id", channelID, "user_id", userID, "format", format, "error", err.Error())
		http.Error(w, "Failed to render the export file.", http.StatusInternalServerError)
		return
	}

	filename := buildExportFilename(payload.Channel, weeks, format)
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s\"", filename))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(http.StatusOK)
	if _, writeErr := w.Write(fileContent); writeErr != nil {
		p.API.LogError("Failed to write export response", "channel_id", channelID, "user_id", userID, "error", writeErr.Error())
	}
}

func parseWeeks(raw string, defaultWeeks int, maxWeeks int) (int, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return defaultWeeks, nil
	}

	weeks, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("weeks must be an integer between 1 and %d", maxWeeks)
	}
	if weeks < 1 || weeks > maxWeeks {
		return 0, fmt.Errorf("weeks must be between 1 and %d", maxWeeks)
	}

	return weeks, nil
}

func (p *Plugin) authorizeExport(userID string, channel *model.Channel) error {
	switch string(channel.Type) {
	case exportChannelTypeDirect, exportChannelTypeOpen, exportChannelTypePrivate:
	default:
		return fmt.Errorf("only direct and standard channels can be exported")
	}

	if _, appErr := p.API.GetChannelMember(channel.Id, userID); appErr != nil {
		p.API.LogError("Denied export for non-member", "channel_id", channel.Id, "user_id", userID, "error", appErr.Error())
		return fmt.Errorf("only current channel members can export this conversation")
	}

	return nil
}

func (p *Plugin) buildExportPayload(channel *model.Channel, requesterUserID string, weeks int) (*exportPayload, error) {
	now := time.Now().UTC()
	since := now.AddDate(0, 0, -(weeks * 7))

	posts, err := p.collectExportPosts(channel.Id, since)
	if err != nil {
		return nil, err
	}

	users := p.resolveExportUsers(posts)
	channelSummary := p.buildChannelSummary(channel, requesterUserID, users)
	messages := make([]exportMessage, 0, len(posts))
	for _, post := range posts {
		user := users[post.UserId]
		messages = append(messages, exportMessage{
			ID:              post.Id,
			CreatedAt:       formatUnixMillis(post.CreateAt),
			CreatedAtUnixMs: post.CreateAt,
			UserID:          post.UserId,
			Username:        user.Username,
			DisplayName:     user.DisplayName,
			RootID:          post.RootId,
			Type:            post.Type,
			Message:         post.Message,
			FileIDs:         append([]string(nil), post.FileIds...),
		})
	}

	return &exportPayload{
		ExportedAt:   now.Format(time.RFC3339),
		RequestedBy:  requesterUserID,
		RangeWeeks:   weeks,
		From:         since.Format(time.RFC3339),
		To:           now.Format(time.RFC3339),
		MessageCount: len(messages),
		Channel:      channelSummary,
		Messages:     messages,
	}, nil
}

func (p *Plugin) collectExportPosts(channelID string, since time.Time) ([]*model.Post, error) {
	sinceMillis := since.UnixMilli()
	posts := make([]*model.Post, 0, exportPageSize)

	for page := 0; ; page++ {
		postList, appErr := p.API.GetPostsForChannel(channelID, page, exportPageSize)
		if appErr != nil {
			return nil, appErr
		}
		if postList == nil || len(postList.Order) == 0 {
			break
		}

		oldestCreateAt := int64(0)
		for _, postID := range postList.Order {
			post := postList.Posts[postID]
			if post == nil {
				continue
			}
			if oldestCreateAt == 0 || post.CreateAt < oldestCreateAt {
				oldestCreateAt = post.CreateAt
			}
			if post.DeleteAt != 0 || post.CreateAt < sinceMillis {
				continue
			}
			posts = append(posts, post)
		}

		if len(postList.Order) < exportPageSize {
			break
		}
		if oldestCreateAt != 0 && oldestCreateAt < sinceMillis {
			break
		}
	}

	sort.SliceStable(posts, func(i, j int) bool {
		if posts[i].CreateAt == posts[j].CreateAt {
			return posts[i].Id < posts[j].Id
		}
		return posts[i].CreateAt < posts[j].CreateAt
	})

	return posts, nil
}

func (p *Plugin) resolveExportUsers(posts []*model.Post) map[string]exportUserSummary {
	users := make(map[string]exportUserSummary, len(posts))
	for _, post := range posts {
		if post == nil || post.UserId == "" {
			continue
		}
		if _, ok := users[post.UserId]; ok {
			continue
		}

		user, appErr := p.API.GetUser(post.UserId)
		if appErr != nil || user == nil {
			p.API.LogError("Failed to load export user", "user_id", post.UserId, "error", appErrString(appErr))
			users[post.UserId] = fallbackUserSummary(post.UserId)
			continue
		}

		users[post.UserId] = exportUserSummary{
			UserID:      user.Id,
			Username:    user.Username,
			DisplayName: userDisplayName(user),
		}
	}

	return users
}

func (p *Plugin) buildChannelSummary(channel *model.Channel, requesterUserID string, users map[string]exportUserSummary) exportChannelSummary {
	summary := exportChannelSummary{
		ID:          channel.Id,
		Type:        string(channel.Type),
		Name:        channel.Name,
		DisplayName: channelDisplayName(channel),
		TeamID:      channel.TeamId,
	}

	if string(channel.Type) != exportChannelTypeDirect {
		return summary
	}

	otherUserID := channel.GetOtherUserIdForDM(requesterUserID)
	if otherUserID == "" {
		return summary
	}

	if user, ok := users[otherUserID]; ok {
		summary.Counterpart = &user
		if summary.DisplayName == "" {
			summary.DisplayName = user.DisplayName
		}
		return summary
	}

	user, appErr := p.API.GetUser(otherUserID)
	if appErr != nil || user == nil {
		p.API.LogError("Failed to load DM counterpart", "user_id", otherUserID, "error", appErrString(appErr))
		fallback := fallbackUserSummary(otherUserID)
		summary.Counterpart = &fallback
		if summary.DisplayName == "" {
			summary.DisplayName = fallback.DisplayName
		}
		return summary
	}

	counterpart := exportUserSummary{
		UserID:      user.Id,
		Username:    user.Username,
		DisplayName: userDisplayName(user),
	}
	summary.Counterpart = &counterpart
	if summary.DisplayName == "" {
		summary.DisplayName = counterpart.DisplayName
	}
	return summary
}

func renderExportPayload(payload *exportPayload, format string) ([]byte, string, error) {
	switch format {
	case "json":
		data, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return nil, "", err
		}
		return append(data, '\n'), "application/json; charset=utf-8", nil
	case "csv":
		return renderExportCSV(payload)
	case "txt":
		fallthrough
	default:
		return renderExportText(payload), "text/plain; charset=utf-8", nil
	}
}

func renderExportCSV(payload *exportPayload) ([]byte, string, error) {
	buffer := &bytes.Buffer{}
	writer := csv.NewWriter(buffer)

	if err := writer.Write([]string{
		"post_id",
		"created_at",
		"created_at_unix_ms",
		"user_id",
		"username",
		"display_name",
		"root_id",
		"type",
		"message",
		"file_ids",
	}); err != nil {
		return nil, "", err
	}

	for _, message := range payload.Messages {
		if err := writer.Write([]string{
			message.ID,
			message.CreatedAt,
			strconv.FormatInt(message.CreatedAtUnixMs, 10),
			message.UserID,
			message.Username,
			message.DisplayName,
			message.RootID,
			message.Type,
			message.Message,
			strings.Join(message.FileIDs, ","),
		}); err != nil {
			return nil, "", err
		}
	}

	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, "", err
	}

	return buffer.Bytes(), "text/csv; charset=utf-8", nil
}

func renderExportText(payload *exportPayload) []byte {
	var buffer strings.Builder
	buffer.WriteString(fmt.Sprintf("Channel: %s\n", payload.Channel.DisplayName))
	buffer.WriteString(fmt.Sprintf("Channel ID: %s\n", payload.Channel.ID))
	buffer.WriteString(fmt.Sprintf("Channel Type: %s\n", payload.Channel.Type))
	buffer.WriteString(fmt.Sprintf("Requested By: %s\n", payload.RequestedBy))
	buffer.WriteString(fmt.Sprintf("Range: %s to %s\n", payload.From, payload.To))
	buffer.WriteString(fmt.Sprintf("Messages: %d\n\n", payload.MessageCount))

	for _, message := range payload.Messages {
		buffer.WriteString(fmt.Sprintf("[%s] %s", message.CreatedAt, message.DisplayName))
		if message.Username != "" && message.Username != message.DisplayName {
			buffer.WriteString(fmt.Sprintf(" (@%s)", message.Username))
		}
		buffer.WriteString(": ")
		buffer.WriteString(formatTextMessage(message.Message))
		if len(message.FileIDs) > 0 {
			buffer.WriteString(fmt.Sprintf(" [files=%s]", strings.Join(message.FileIDs, ",")))
		}
		if message.RootID != "" {
			buffer.WriteString(fmt.Sprintf(" [thread=%s]", message.RootID))
		}
		if message.Type != "" {
			buffer.WriteString(fmt.Sprintf(" [type=%s]", message.Type))
		}
		buffer.WriteString("\n")
	}

	return []byte(buffer.String())
}

func buildExportFilename(channel exportChannelSummary, weeks int, format string) string {
	base := channel.DisplayName
	if base == "" {
		base = channel.Name
	}
	base = sanitizeFilenamePart(base)
	if base == "" {
		base = "conversation"
	}

	timestamp := time.Now().UTC().Format("20060102T150405Z")
	return fmt.Sprintf("chatdump_%s_%dw_%s.%s", base, weeks, timestamp, format)
}

func channelDisplayName(channel *model.Channel) string {
	if strings.TrimSpace(channel.DisplayName) != "" {
		return channel.DisplayName
	}
	return channel.Name
}

func userDisplayName(user *model.User) string {
	fullName := strings.TrimSpace(strings.TrimSpace(user.FirstName) + " " + strings.TrimSpace(user.LastName))
	switch {
	case fullName != "":
		return fullName
	case strings.TrimSpace(user.Nickname) != "":
		return user.Nickname
	case strings.TrimSpace(user.Username) != "":
		return user.Username
	default:
		return user.Id
	}
}

func fallbackUserSummary(userID string) exportUserSummary {
	shortID := userID
	if len(shortID) > 8 {
		shortID = shortID[:8]
	}
	label := "unknown-user"
	if shortID != "" {
		label = "user-" + shortID
	}

	return exportUserSummary{
		UserID:      userID,
		Username:    label,
		DisplayName: label,
	}
}

func formatUnixMillis(value int64) string {
	return time.UnixMilli(value).UTC().Format(time.RFC3339)
}

func formatTextMessage(message string) string {
	trimmed := strings.ReplaceAll(strings.ReplaceAll(message, "\r\n", "\n"), "\n", "\\n")
	if trimmed == "" {
		return "(no text)"
	}
	return trimmed
}

func sanitizeFilenamePart(value string) string {
	lowered := strings.ToLower(strings.TrimSpace(value))
	var builder strings.Builder
	lastDash := false

	for _, char := range lowered {
		if (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') {
			builder.WriteRune(char)
			lastDash = false
			continue
		}
		if lastDash || builder.Len() == 0 {
			continue
		}
		builder.WriteByte('-')
		lastDash = true
	}

	return strings.Trim(builder.String(), "-")
}

func (p *Plugin) writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		p.API.LogError("Failed to write JSON response", "error", err.Error())
	}
}

func (p *Plugin) writeAppError(w http.ResponseWriter, appErr *model.AppError, fallbackStatus int, fallbackMessage string) {
	if appErr == nil {
		http.Error(w, fallbackMessage, fallbackStatus)
		return
	}

	status := fallbackStatus
	if appErr.StatusCode != 0 {
		status = appErr.StatusCode
	}
	http.Error(w, appErr.Error(), status)
}

func appErrString(appErr *model.AppError) string {
	if appErr == nil {
		return ""
	}
	return appErr.Error()
}
