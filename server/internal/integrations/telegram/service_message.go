package telegram

// serviceEvents are the fields that make a message a service message:
// Telegram's record of something a member did in the chat, such as pinning a
// message or joining. It comes as a message from that member, with no content.
type serviceEvents struct {
	PinnedMessage                present `json:"pinned_message,omitempty"`
	MessageAutoDeleteTimer       present `json:"message_auto_delete_timer_changed,omitempty"`
	ChatBackgroundSet            present `json:"chat_background_set,omitempty"`
	WriteAccessAllowed           present `json:"write_access_allowed,omitempty"`
	ForumTopicCreated            present `json:"forum_topic_created,omitempty"`
	ForumTopicEdited             present `json:"forum_topic_edited,omitempty"`
	ForumTopicClosed             present `json:"forum_topic_closed,omitempty"`
	ForumTopicReopened           present `json:"forum_topic_reopened,omitempty"`
	GeneralForumTopicHidden      present `json:"general_forum_topic_hidden,omitempty"`
	GeneralForumTopicUnhidden    present `json:"general_forum_topic_unhidden,omitempty"`
	NewChatMembers               present `json:"new_chat_members,omitempty"`
	CommunityChatJoined          present `json:"community_chat_joined,omitempty"`
	LeftChatMember               present `json:"left_chat_member,omitempty"`
	NewChatTitle                 present `json:"new_chat_title,omitempty"`
	NewChatPhoto                 present `json:"new_chat_photo,omitempty"`
	DeleteChatPhoto              present `json:"delete_chat_photo,omitempty"`
	GroupChatCreated             present `json:"group_chat_created,omitempty"`
	SupergroupChatCreated        present `json:"supergroup_chat_created,omitempty"`
	VideoChatScheduled           present `json:"video_chat_scheduled,omitempty"`
	VideoChatStarted             present `json:"video_chat_started,omitempty"`
	VideoChatEnded               present `json:"video_chat_ended,omitempty"`
	VideoChatParticipantsInvited present `json:"video_chat_participants_invited,omitempty"`
	BoostAdded                   present `json:"boost_added,omitempty"`
	ChecklistTasksDone           present `json:"checklist_tasks_done,omitempty"`
	ChecklistTasksAdded          present `json:"checklist_tasks_added,omitempty"`
}

func (e serviceEvents) isServiceMessage() bool { return e != serviceEvents{} }

// present is true when the message has the field, whatever its value.
type present bool

func (p *present) UnmarshalJSON([]byte) error {
	*p = true
	return nil
}
