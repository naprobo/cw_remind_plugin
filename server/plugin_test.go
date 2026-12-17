package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestSaveReminderReturnsNilAfterSuccessfulKVWrites(t *testing.T) {
	api := &plugintest.API{}
	reminder := &Reminder{ID: "reminder-id"}

	api.On("KVGet", indexKey).Return([]byte(nil), nil).Once()
	api.On("KVSet", reminderKey(reminder.ID), mock.Anything).Return(nil).Once()
	api.On("KVSet", indexKey, mock.Anything).Return(nil).Once()

	p := &Plugin{}
	p.SetAPI(api)

	require.NoError(t, p.saveReminder(reminder))
	api.AssertExpectations(t)
}

func TestListRemindersShowsAllChannelCreatorsAndSortsNewestFirst(t *testing.T) {
	api := &plugintest.API{}
	reminders := map[string]Reminder{
		"older":         {ID: "older", CreatorID: "user-1", ChannelID: "channel-1", CreatedAt: 100},
		"newer":         {ID: "newer", CreatorID: "user-1", ChannelID: "channel-1", CreatedAt: 300},
		"other-user":    {ID: "other-user", CreatorID: "user-2", ChannelID: "channel-1", CreatedAt: 400},
		"other-channel": {ID: "other-channel", CreatorID: "user-1", ChannelID: "channel-2", CreatedAt: 500},
	}
	ids, err := json.Marshal([]string{"older", "other-channel", "newer", "other-user"})
	require.NoError(t, err)
	api.On("KVGet", indexKey).Return(ids, nil).Once()
	for _, id := range []string{"older", "other-channel", "newer", "other-user"} {
		data, marshalErr := json.Marshal(reminders[id])
		require.NoError(t, marshalErr)
		api.On("KVGet", reminderKey(id)).Return(data, nil).Once()
	}

	p := &Plugin{}
	p.SetAPI(api)

	got, err := p.listReminders("channel-1")
	require.NoError(t, err)
	require.Equal(t, []string{"other-user", "newer", "older"}, []string{got[0].ID, got[1].ID, got[2].ID})
	api.AssertExpectations(t)
}

func TestPublicReminderHidesActionToken(t *testing.T) {
	reminder := &Reminder{ID: "reminder-id", ActionToken: "private-token"}

	public := publicReminder(reminder)

	require.Empty(t, public.ActionToken)
	require.Equal(t, "private-token", reminder.ActionToken)
}

func TestReminderPostViewResolvesProfilesForExistingReminders(t *testing.T) {
	api := &plugintest.API{}
	p := &Plugin{}
	p.SetAPI(api)
	reminder := &Reminder{
		ID: "reminder-id", CreatorID: "creator", ActionToken: "private-token",
		TargetUsers: []ReminderUser{{ID: "target", Username: "tanaka"}},
		Completions: []Completion{{UserID: "target", Username: "tanaka"}},
	}
	api.On("GetUsersByIds", mock.MatchedBy(func(ids []string) bool {
		return len(ids) == 2 && ((ids[0] == "creator" && ids[1] == "target") || (ids[0] == "target" && ids[1] == "creator"))
	})).Return([]*model.User{
		{Id: "creator", Nickname: "Kai"},
		{Id: "target", FirstName: "Hana", LastName: "Tanaka"},
	}, nil).Once()

	view := p.reminderPostView(reminder)

	require.Empty(t, view.ActionToken)
	require.Equal(t, "Kai", view.Profiles["creator"].Nickname)
	require.Equal(t, reminderProfile{FirstName: "Hana", LastName: "Tanaka"}, view.Profiles["target"])
	api.AssertExpectations(t)
}

func TestCompleteReminderRecordsTargetUser(t *testing.T) {
	api := &plugintest.API{}
	reminder := Reminder{
		ID:          "reminder-id",
		ChannelID:   "channel-id",
		ActionToken: "private-token",
		TargetUsers: []ReminderUser{{ID: "user-id", Username: "alice"}},
	}
	data, err := json.Marshal(reminder)
	require.NoError(t, err)
	api.On("KVGet", reminderKey(reminder.ID)).Return(data, nil).Once()
	api.On("KVSet", reminderKey(reminder.ID), mock.Anything).Return(nil).Once()

	p := &Plugin{}
	p.SetAPI(api)
	completed, alreadyCompleted, err := p.setUserStatus(reminder.ID, reminder.ActionToken, "user-id", reminder.ChannelID, "completed")

	require.NoError(t, err)
	require.False(t, alreadyCompleted)
	require.Len(t, completed.Completions, 1)
	require.Equal(t, "alice", completed.Completions[0].Username)
	require.True(t, allTargetsCompleted(completed))
	api.AssertExpectations(t)
}

func TestCompleteReminderRejectsNonTargetUser(t *testing.T) {
	api := &plugintest.API{}
	reminder := Reminder{
		ID:          "reminder-id",
		ChannelID:   "channel-id",
		ActionToken: "private-token",
		TargetUsers: []ReminderUser{{ID: "user-id", Username: "alice"}},
	}
	data, err := json.Marshal(reminder)
	require.NoError(t, err)
	api.On("KVGet", reminderKey(reminder.ID)).Return(data, nil).Once()

	p := &Plugin{}
	p.SetAPI(api)
	_, _, err = p.setUserStatus(reminder.ID, reminder.ActionToken, "other-user", reminder.ChannelID, "completed")

	require.EqualError(t, err, "このリマインダーの対象ユーザーではありません。")
	api.AssertExpectations(t)
}

func TestAcknowledgementRemainsPending(t *testing.T) {
	api := &plugintest.API{}
	reminder := Reminder{
		ID:          "reminder-id",
		ChannelID:   "channel-id",
		ActionToken: "private-token",
		TargetUsers: []ReminderUser{{ID: "user-id", Username: "alice"}},
	}
	data, err := json.Marshal(reminder)
	require.NoError(t, err)
	api.On("KVGet", reminderKey(reminder.ID)).Return(data, nil).Once()
	api.On("KVSet", reminderKey(reminder.ID), mock.Anything).Return(nil).Once()

	p := &Plugin{}
	p.SetAPI(api)
	acknowledged, unchanged, err := p.setUserStatus(reminder.ID, reminder.ActionToken, "user-id", reminder.ChannelID, "acknowledged")

	require.NoError(t, err)
	require.False(t, unchanged)
	require.Len(t, acknowledged.Acknowledgements, 1)
	require.Equal(t, []ReminderUser{{ID: "user-id", Username: "alice"}}, pendingUsers(acknowledged))
	require.False(t, allTargetsCompleted(acknowledged))
	api.AssertExpectations(t)
}

func TestFencedContentUsesLongerFenceForEmbeddedBackticks(t *testing.T) {
	require.Equal(t, "```\nplain\n```", fencedContent("plain"))
	require.Equal(t, "````\ninside ``` fence\n````", fencedContent("inside ``` fence"))
}

func TestReminderFallbackMessageUsesEnglishLabels(t *testing.T) {
	reminder := &Reminder{
		Title:           "Quarterly report",
		Content:         "Submit the report",
		DueDate:         "2026-09-30",
		Timezone:        "Asia/Tokyo",
		CreatorUsername: "alice",
		TargetUsers:     []ReminderUser{{ID: "user-id", Username: "bob"}},
	}

	message := reminderFallbackMessage(reminder, false, "@bob")

	require.Contains(t, message, "Due date:")
	require.Contains(t, message, "Created by:")
	require.Contains(t, message, "Not handled (1):")
	require.False(t, strings.Contains(message, "期限:"))
}

func TestSetReminderPostPropsAddsRendererData(t *testing.T) {
	post := &model.Post{}
	reminder := &Reminder{ID: "reminder-id", ActionToken: "private-token"}

	setReminderPostProps(post, reminder, true)

	require.Equal(t, "reminder-id", post.Props["reminder_id"])
	require.Equal(t, "true", post.Props["reminder_announcement"])
	require.NotZero(t, post.Props["reminder_revision"])
}

func TestReminderPostTypeFitsMattermostDatabaseColumn(t *testing.T) {
	require.LessOrEqual(t, len(reminderPostType), 26)
}

func TestReminderAttachmentPreservesWebPostTypeAndUpdatesActions(t *testing.T) {
	post := &model.Post{Type: reminderPostType}
	reminder := &Reminder{
		ID: "reminder-id", ActionToken: "private-token",
		TargetUsers: []ReminderUser{{ID: "user-id", Username: "alice"}},
	}
	setReminderAttachment(post, reminder)
	require.Equal(t, reminderPostType, post.Type)
	require.NotNil(t, post.GetAction("acknowledge"))
	require.NotNil(t, post.GetAction("complete"))

	reminder.Acknowledgements = []Acknowledgement{{UserID: "user-id"}}
	setReminderAttachment(post, reminder)
	require.Nil(t, post.GetAction("acknowledge"))
	require.NotNil(t, post.GetAction("complete"))

	reminder.Completions = []Completion{{UserID: "user-id"}}
	setReminderAttachment(post, reminder)
	require.Nil(t, post.GetProps()[model.PostPropsAttachments])

	reminder.Completions = nil
	reminder.DeletedAt = 1
	setReminderAttachment(post, reminder)
	require.Nil(t, post.GetProps()[model.PostPropsAttachments])
}
