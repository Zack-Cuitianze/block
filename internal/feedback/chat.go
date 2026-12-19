package feedback

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"block/internal/files"
)

// The conversation side of the protocol. Every report sent with an owner
// token joins one conversation per device, which the device reads back:
//
//	GET  {base}/conversation?project=block   Bearer owner -> Conversation
//	POST {base}/conversation/read            Bearer owner, {"project","messageId"}
//	GET  {base}/media/{messageId}/{index}    Bearer owner -> file bytes

// Role says who wrote a message.
type Role string

const (
	RoleUser   Role = "user"
	RoleAuthor Role = "admin"
)

// MessageFile is one file a message carries, as the service lists it.
type MessageFile struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
	Type  string `json:"type"`
	Size  int64  `json:"size"`
	Kind  string `json:"kind"` // image, video, file, log
}

// Message is one line of the conversation.
type Message struct {
	ID      string        `json:"id"`
	Role    Role          `json:"role"`
	Message string        `json:"message"`
	At      string        `json:"at"`
	Files   []MessageFile `json:"files"`
	// Recalled: the author took this reply back; the service sends no text.
	Recalled bool `json:"recalled,omitempty"`
}

// Time parses At; zero when it does not parse.
func (m Message) Time() time.Time {
	t, _ := time.Parse(time.RFC3339Nano, m.At)
	return t
}

// Conversation is this device's thread with the author.
type Conversation struct {
	ID          string    `json:"conversationId"`
	Messages    []Message `json:"messages"`
	UnreadCount int       `json:"unreadCount"`
}

// LastAuthorID is the id of the newest author message, "" when none.
func (c Conversation) LastAuthorID() string {
	for i := len(c.Messages) - 1; i >= 0; i-- {
		if c.Messages[i].Role == RoleAuthor {
			return c.Messages[i].ID
		}
	}
	return ""
}

var (
	ownerMu  sync.Mutex
	ownerVal string
)

// Owner returns this device's conversation token, creating it on first use.
// It only lets the device read its own feedback thread, so it lives in the
// data directory next to the rest of Block's state.
func Owner() string {
	ownerMu.Lock()
	defer ownerMu.Unlock()
	if ownerVal != "" {
		return ownerVal
	}
	path := filepath.Join(files.AppDataDir(), "feedback-owner")
	if raw, err := os.ReadFile(path); err == nil {
		if tok := strings.TrimSpace(string(raw)); len(tok) >= 32 && len(tok) <= 128 {
			ownerVal = tok
			return ownerVal
		}
	}
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	tok := hex.EncodeToString(b[:])
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	if err := files.WriteFileAtomic(path, []byte(tok), 0o600); err != nil {
		files.LogWarnf("feedback owner token not saved: %v", err)
	}
	ownerVal = tok
	return ownerVal
}

// HasOwner reports whether this device ever made its token, i.e. may have a
// conversation worth checking for replies.
func HasOwner() bool {
	ownerMu.Lock()
	has := ownerVal != ""
	ownerMu.Unlock()
	if has {
		return true
	}
	_, err := os.Stat(filepath.Join(files.AppDataDir(), "feedback-owner"))
	return err == nil
}

var chatClient = &http.Client{Transport: feedbackTransport, Timeout: 30 * time.Second}

func chatRequest(ctx context.Context, method, path string, body io.Reader) (*http.Response, error) {
	base := Endpoint()
	if base == "" {
		return nil, errors.New("feedback service is not configured")
	}
	owner := Owner()
	if owner == "" {
		return nil, errors.New("feedback owner token unavailable")
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+owner)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := chatClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		return nil, fmt.Errorf("feedback: http %d", resp.StatusCode)
	}
	return resp, nil
}

// LoadConversation fetches this device's thread.
func LoadConversation(ctx context.Context) (Conversation, error) {
	resp, err := chatRequest(ctx, http.MethodGet, "/conversation?project=block", nil)
	if err != nil {
		return Conversation{}, err
	}
	defer resp.Body.Close()
	var out Conversation
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&out); err != nil {
		return Conversation{}, err
	}
	return out, nil
}

// MarkRead tells the service the thread was read up to messageID.
func MarkRead(ctx context.Context, messageID string) error {
	body, _ := json.Marshal(map[string]string{"project": "block", "messageId": messageID})
	resp, err := chatRequest(ctx, http.MethodPost, "/conversation/read", bytes.NewReader(body))
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// FetchMedia downloads one file of a message, up to limit bytes.
func FetchMedia(ctx context.Context, messageID string, index int, limit int64) ([]byte, error) {
	path := fmt.Sprintf("/media/%s/%d", url.PathEscape(messageID), index)
	resp, err := chatRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

// PastedImage turns image bytes from the clipboard into an attachment,
// compressed like a picked image. ext is the file extension without a dot.
func PastedImage(raw []byte, ext string) (Attachment, error) {
	if len(raw) == 0 {
		return Attachment{}, errors.New("feedback: pasted image is empty")
	}
	suffix := "." + strings.ToLower(ext)
	if classifyExt(suffix) != KindImage {
		return Attachment{}, errors.New("feedback: invalid pasted image extension")
	}
	att := Attachment{
		ID:        newAttachmentID(),
		Name:      "image-" + time.Now().Format("150405") + "-" + newAttachmentID()[:4] + "." + ext,
		Kind:      KindImage,
		OrigBytes: int64(len(raw)),
		pasted:    true,
	}
	// A paste has no user-owned source file. Pick the upload bytes in memory
	// and keep exactly one private file for preview, send and retry.
	if err := att.saveCompressedImage(raw, suffix); err != nil {
		return Attachment{}, err
	}
	if !att.Temp {
		if err := att.snapshot(bytes.NewReader(raw), suffix); err != nil {
			return Attachment{}, err
		}
	}
	att.Path = att.UploadPath
	return att, nil
}
