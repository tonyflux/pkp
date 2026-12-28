package services

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/tonyflux/pkp/internal/i18n"
	"github.com/tonyflux/pkp/internal/netproxy"
)

var (
	errPersonalService  = i18n.New("无法连接 PKP 登录服务，请稍后再试")
	errPersonalAuth     = i18n.New("PKP 登录已失效，请重新连接")
	errPersonalConflict = i18n.New("另一台设备刚更新了备份，请核对后再试")
)

// Only the public key and proof leave the app at login. PKP sessions are
// independent of PikPak credentials and never cross the webview bridge.
type personalSession struct {
	Token     string `json:"token"`
	ExpiresAt int64  `json:"expiresAt"`
	personalPointer
}

type personalPointer struct {
	BackupID   string `json:"backupId"`
	BackedUpAt string `json:"backedUpAt"`
}

func personalHex(value string, size int) bool {
	if len(value) != size*2 {
		return false
	}
	for _, c := range value {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func (p personalPointer) valid() bool {
	if p.BackupID == "" {
		return p.BackedUpAt == ""
	}
	_, err := time.Parse(time.RFC3339, p.BackedUpAt)
	return err == nil && personalHex(p.BackupID, 16)
}

// Plain HTTP is only for a loopback fixture on its configured origin.
func personalTransportAllowed(u *url.URL, base string) bool {
	return u.User == nil && u.Hostname() != "" && (u.Scheme == "https" ||
		u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback() && "http://"+u.Host == base)
}

func (d *DriveService) personalRequest(ctx context.Context, method, path, token string, input, output any) error {
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return errPersonalService
		}
		body = bytes.NewReader(data)
	}
	base := d.opts.PersonalAPIURL
	req, err := http.NewRequestWithContext(ctx, method, base+"/v1/"+path, body)
	if err != nil || !personalTransportAllowed(req.URL, base) {
		return errPersonalService
	}
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := *netproxy.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return errPersonalService
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return errPersonalAuth
	case http.StatusConflict:
		return errPersonalConflict
	case http.StatusTooManyRequests:
		return errLicenseRateLimited
	case http.StatusNoContent:
		if output == nil {
			return nil
		}
	case http.StatusOK:
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
		if err == nil && len(raw) <= 4096 && output != nil && json.Unmarshal(raw, output) == nil {
			return nil
		}
	}
	return errPersonalService
}

func (p *personalOp) authenticate(ctx context.Context) error {
	var nonce struct {
		Challenge string `json:"challenge"`
	}
	if err := p.d.personalRequest(ctx, http.MethodPost, "challenge", "", nil, &nonce); err != nil {
		return err
	}
	if !personalHex(nonce.Challenge, 32) {
		return errPersonalService
	}
	// Don't create an identity on an unreachable service or register a key
	// we couldn't publish. A failed exchange can reuse the verified file.
	if p.credential != nil {
		if err := p.saveIdentity(ctx); err != nil {
			return err
		}
		p.credential = nil
	}
	if err := p.live(ctx); err != nil {
		return err
	}
	signature := ed25519.Sign(p.key, []byte("pkp-personal-v1\n"+nonce.Challenge))
	proof := map[string]string{"publicKey": p.publicKey(), "challenge": nonce.Challenge, "signature": hex.EncodeToString(signature)}
	var session personalSession
	if err := p.d.personalRequest(ctx, http.MethodPost, "login", "", proof, &session); err != nil {
		return err
	}
	if !personalHex(session.Token, 32) || session.ExpiresAt <= time.Now().Unix() || !session.valid() {
		return errPersonalService
	}
	p.session = session
	return nil
}

// Only an explicit 401 permits replay: a lost PUT response is not proof it
// didn't commit. The original compare-and-set protects newer device backups.
func (p *personalOp) pointer(ctx context.Context, next string) error {
	var input any
	method := http.MethodGet
	if next != "" {
		method = http.MethodPut
		input = map[string]string{"previous": p.session.BackupID, "id": next}
	}
	var result personalPointer
	send := func() error {
		if err := p.live(ctx); err != nil {
			return err
		}
		return p.d.personalRequest(ctx, method, "preferences", p.session.Token, input, &result)
	}
	err := send()
	if errors.Is(err, errPersonalAuth) {
		p.session = personalSession{}
		if err := p.authenticate(ctx); err != nil {
			return err
		}
		err = send()
	}
	if err != nil {
		return err
	}
	if !result.valid() || next != "" && result.BackupID != next {
		return errPersonalService
	}
	p.session.personalPointer = result
	return nil
}

func (p *personalOp) publicKey() string {
	return hex.EncodeToString(p.key.Public().(ed25519.PublicKey))
}
