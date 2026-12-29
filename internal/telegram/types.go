package telegram

import "encoding/json"

type Update struct {
	Self          *ChatMemberUpdate `json:"my_chat_member,omitempty"`
	UpdateID      int64             `json:"update_id"`
	Message       *Message          `json:"message,omitempty"`
	ChatMember    *ChatMemberUpdate `json:"chat_member,omitempty"`
	CallbackQuery *CallbackQuery    `json:"callback_query,omitempty"`
}

type ChatMemberUpdate struct {
	Chat          Chat       `json:"chat"`
	From          User       `json:"from"`
	Date          int64      `json:"date"`
	OldChatMember ChatMember `json:"old_chat_member"`
	NewChatMember ChatMember `json:"new_chat_member"`
}

type ChatMember struct {
	Member   bool   `json:"is_member"`
	Delete   bool   `json:"can_delete_messages"`
	Restrict bool   `json:"can_restrict_members"`
	User     User   `json:"user"`
	Status   string `json:"status"`
}

type Message struct {
	Saved      []byte   `json:"-"`
	HasMedia   bool     `json:"-"`
	Thread     int64    `json:"message_thread_id,omitempty"`
	Ephemeral  int64    `json:"ephemeral_message_id,omitempty"`
	Reply      *Message `json:"reply_to_message,omitempty"`
	Join       []User   `json:"new_chat_members,omitempty"`
	SenderChat *Chat    `json:"sender_chat,omitempty"`

	MessageID int64  `json:"message_id"`
	From      *User  `json:"from,omitempty"`
	Chat      Chat   `json:"chat"`
	Text      string `json:"text,omitempty"`
}

type CallbackQuery struct {
	ID      string   `json:"id"`
	From    User     `json:"from"`
	Message *Message `json:"message,omitempty"`
	Data    string   `json:"data,omitempty"`
}

type Chat struct {
	ID       int64  `json:"id"`
	Type     string `json:"type"`
	Title    string `json:"title,omitempty"`
	Username string `json:"username,omitempty"`
}

type User struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name,omitempty"`
	Username  string `json:"username,omitempty"`
}

func (m *Message) Content() bool { return m.Text != "" || m.HasMedia }
func (m *Message) UnmarshalJSON(b []byte) error {
	type plain Message
	if err := json.Unmarshal(b, (*plain)(m)); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		return err
	}
	m.Saved = recoveryData(fields)
	for _, k := range []string{"photo", "animation", "audio", "document", "story", "video", "video_note", "voice", "contact", "dice", "game", "poll", "venue", "location", "sticker", "paid_media", "live_photo", "checklist", "rich_message", "caption"} {
		if _, ok := fields[k]; ok {
			m.HasMedia = true
			break
		}
	}
	return nil
}

// Keep only the fields needed to resend content if the owner's copy disappears.
func recoveryData(fields map[string]json.RawMessage) []byte {
	data := map[string]any{}
	if text, ok := fields["text"]; ok {
		data["method"] = "sendMessage"
		data["text"] = text
		if v, ok := fields["entities"]; ok {
			data["entities"] = v
		}
	} else {
		type file struct {
			ID string `json:"file_id"`
		}
		for _, k := range []string{"photo", "animation", "video", "audio", "voice", "video_note", "sticker", "document"} {
			raw, ok := fields[k]
			if !ok {
				continue
			}
			var f file
			if k == "photo" {
				var photos []file
				if json.Unmarshal(raw, &photos) != nil || len(photos) == 0 {
					continue
				}
				f = photos[len(photos)-1]
			} else if json.Unmarshal(raw, &f) != nil {
				continue
			}
			if f.ID == "" {
				continue
			}
			data["method"] = map[string]string{"photo": "sendPhoto", "animation": "sendAnimation", "video": "sendVideo", "audio": "sendAudio", "voice": "sendVoice", "video_note": "sendVideoNote", "sticker": "sendSticker", "document": "sendDocument"}[k]
			data[k] = f.ID
			for _, key := range []string{"caption", "caption_entities", "has_spoiler"} {
				if v, ok := fields[key]; ok {
					data[key] = v
				}
			}
			break
		}
	}
	if data["method"] == nil {
		return nil
	}
	b, _ := json.Marshal(data)
	return b
}
