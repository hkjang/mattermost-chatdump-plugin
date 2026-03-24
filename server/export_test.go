package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/stretchr/testify/assert"
)

func TestHandleExportSettingsDefaults(t *testing.T) {
	assert := assert.New(t)

	api := &plugintest.API{}
	plugin := Plugin{}
	plugin.SetAPI(api)
	plugin.router = plugin.initRouter()

	request := httptest.NewRequest(http.MethodGet, "/api/v1/export/settings", nil)
	request.Header.Set("Mattermost-User-ID", "requester")
	recorder := httptest.NewRecorder()

	plugin.ServeHTTP(nil, recorder, request)

	response := recorder.Result()
	defer func() { _ = response.Body.Close() }()

	assert.Equal(http.StatusOK, response.StatusCode)

	var payload exportSettings
	err := json.NewDecoder(response.Body).Decode(&payload)
	assert.NoError(err)
	assert.True(payload.Enabled)
	assert.Equal(12, payload.MaxWeeks)
	assert.Equal(4, payload.DefaultWeeks)
	assert.Equal([]string{"txt", "json", "csv"}, payload.AllowedFormats)
	assert.Equal("json", payload.DefaultFormat)
}

func TestHandleExportDownloadJSONForDirectChannel(t *testing.T) {
	assert := assert.New(t)

	api := &plugintest.API{}
	plugin := Plugin{}
	plugin.SetAPI(api)
	plugin.router = plugin.initRouter()
	plugin.configuration = &configuration{
		DefaultFormat: "json",
	}

	now := time.Now().UTC()
	channel := &model.Channel{
		Id:          "channel-id",
		Type:        model.ChannelType(exportChannelTypeDirect),
		Name:        "requester__other",
		DisplayName: "other",
	}
	post1 := &model.Post{
		Id:       "post-1",
		UserId:   "requester",
		CreateAt: now.Add(-2 * time.Hour).UnixMilli(),
		Message:  "hello there",
	}
	post2 := &model.Post{
		Id:       "post-2",
		UserId:   "other",
		CreateAt: now.Add(-1 * time.Hour).UnixMilli(),
		Message:  "hi back",
		FileIds:  []string{"file-1"},
	}

	api.On("GetChannel", "channel-id").Return(channel, (*model.AppError)(nil))
	api.On("GetChannelMember", "channel-id", "requester").Return(&model.ChannelMember{}, (*model.AppError)(nil))
	api.On("GetPostsForChannel", "channel-id", 0, exportPageSize).Return(&model.PostList{
		Order: []string{"post-2", "post-1"},
		Posts: map[string]*model.Post{
			"post-1": post1,
			"post-2": post2,
		},
	}, (*model.AppError)(nil))
	api.On("GetPostsForChannel", "channel-id", 1, exportPageSize).Return(&model.PostList{}, (*model.AppError)(nil))
	api.On("GetUser", "requester").Return(&model.User{Id: "requester", Username: "requester", FirstName: "Req", LastName: "User"}, (*model.AppError)(nil))
	api.On("GetUser", "other").Return(&model.User{Id: "other", Username: "other", FirstName: "Other", LastName: "User"}, (*model.AppError)(nil))

	request := httptest.NewRequest(http.MethodGet, "/api/v1/export/download?channel_id=channel-id&weeks=4&format=json", nil)
	request.Header.Set("Mattermost-User-ID", "requester")
	recorder := httptest.NewRecorder()

	plugin.ServeHTTP(nil, recorder, request)

	response := recorder.Result()
	defer func() { _ = response.Body.Close() }()

	assert.Equal(http.StatusOK, response.StatusCode)
	assert.Contains(response.Header.Get("Content-Type"), "application/json")
	assert.Contains(response.Header.Get("Content-Disposition"), ".json")

	body, err := io.ReadAll(response.Body)
	assert.NoError(err)
	assert.Contains(string(body), "\"message_count\": 2")
	assert.Contains(string(body), "\"channel-id\"")
	assert.Contains(string(body), "\"hello there\"")
	assert.Contains(string(body), "\"hi back\"")
}

func TestHandleExportDownloadRejectsUnsupportedFormat(t *testing.T) {
	assert := assert.New(t)

	api := &plugintest.API{}
	plugin := Plugin{}
	plugin.SetAPI(api)
	plugin.router = plugin.initRouter()

	request := httptest.NewRequest(http.MethodGet, "/api/v1/export/download?channel_id=channel-id&format=xml", nil)
	request.Header.Set("Mattermost-User-ID", "requester")
	recorder := httptest.NewRecorder()

	plugin.ServeHTTP(nil, recorder, request)

	response := recorder.Result()
	defer func() { _ = response.Body.Close() }()

	assert.Equal(http.StatusBadRequest, response.StatusCode)
	body, err := io.ReadAll(response.Body)
	assert.NoError(err)
	assert.Contains(string(body), "Unsupported export format")
}
