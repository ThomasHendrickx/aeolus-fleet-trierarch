package codex

import (
	"bufio"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// login is a ChatGPT login by its two ids, as a session log names its creator: compared, never printed or stored.
type login struct {
	accountID string
	userID    string
}

// loginNow is the ChatGPT login in Codex's auth.json, beside its sessions folder: the tokens' account id and the user id their ID token claims. False when there is none to read, as on an API key.
func (u *Usage) loginNow() (login, bool) {
	text, err := os.ReadFile(filepath.Join(filepath.Dir(u.Sessions), "auth.json"))
	if err != nil {
		return login{}, false
	}
	var auth struct {
		Tokens *struct {
			IDToken   string `json:"id_token"`
			AccountID string `json:"account_id"`
		} `json:"tokens"`
	}
	if json.Unmarshal(text, &auth) != nil || auth.Tokens == nil {
		return login{}, false
	}
	parts := strings.Split(auth.Tokens.IDToken, ".")
	if len(parts) != 3 {
		return login{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return login{}, false
	}
	var claims struct {
		Auth struct {
			ChatGPTUserID string `json:"chatgpt_user_id"`
			UserID        string `json:"user_id"`
		} `json:"https://api.openai.com/auth"`
	}
	if json.Unmarshal(payload, &claims) != nil {
		return login{}, false
	}
	now := login{accountID: auth.Tokens.AccountID, userID: claims.Auth.ChatGPTUserID}
	if now.userID == "" {
		now.userID = claims.Auth.UserID
	}
	return now, now.accountID != "" && now.userID != ""
}

// LoginKey tells one login from another without saying which it is: a hash of its ids, empty without a ChatGPT login.
func (u *Usage) LoginKey() string {
	now, ok := u.loginNow()
	if !ok {
		return ""
	}
	return now.key()
}

// key is the login's hash.
func (now login) key() string {
	sum := sha256.Sum256([]byte(now.accountID + "\n" + now.userID))
	return hex.EncodeToString(sum[:])
}

// isCreatedBy says whether the session log's first line, its session_meta, names the login as its creator.
func isCreatedBy(path string, by login) (bool, error) {
	file, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer file.Close()
	// A first line cut short, of a session just started, is no JSON yet and names nobody.
	first, err := bufio.NewReader(file).ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("read the creator of %s: %w", path, err)
	}
	var meta struct {
		Type    string `json:"type"`
		Payload struct {
			AccountID string `json:"creator_account_id"`
			UserID    string `json:"creator_user_id"`
		} `json:"payload"`
	}
	if json.Unmarshal(first, &meta) != nil || meta.Type != "session_meta" {
		return false, nil
	}
	return meta.Payload.AccountID == by.accountID && meta.Payload.UserID == by.userID, nil
}
