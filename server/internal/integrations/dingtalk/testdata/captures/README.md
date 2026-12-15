# DingTalk bot callback captures

Bot-message callbacks as DingTalk delivered them to a Stream-mode bot, used by
`inbound_capture_test.go`. Every identifier, download code, display name and
link target was replaced with a placeholder before the files were added, and
the session webhook fields, which the adapter does not read, were removed.

| File | What was sent |
| --- | --- |
| `001-095454-text.json` | Forwarded text, direct chat |
| `002-095454-video.json` | Forwarded video, direct chat |
| `003-095454-richText.json` | Forwarded text with a picture, direct chat |
| `005-095455-text.json` | Forwarded text that quotes a merged chat history, direct chat |
| `006-095455-chatRecord.json` | Merged chat history whose entries are text with pictures, plus two entries DingTalk withheld |
| `007-095455-interactiveCard.json` | Forwarded document card |
| `008-095455-text.json` | Forwarded text that quotes a voice message, direct chat |
| `012-095532-text.json` | Forwarded text, group chat |
| `013-095532-richText.json` | Forwarded text with a picture, group chat |
| `015-095532-text.json` | Forwarded text that quotes a merged chat history, group chat |
| `018-095730-picture.json` | Picture, direct chat |
| `020-095743-audio.json` | Voice message, direct chat |
| `022-095821-file.json` | DOCX file, direct chat |
| `026-095852-file.json` | MP3 sent as a file, direct chat |
| `028-095914-file.json` | 25 MB file, direct chat |
| `029-095924-file.json` | File with a non-ASCII name, direct chat |
| `032-095946-picture.json` | Forwarded picture, direct chat |
| `036-100022-chatRecord.json` | Merged chat history of two texts and three items DingTalk withheld |
| `037-100038-richText.json` | Text with a picture that @-mentions the bot, group chat |
