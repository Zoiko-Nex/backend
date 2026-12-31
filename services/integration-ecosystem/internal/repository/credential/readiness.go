package credential

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	domcred "zoikonex/integration-ecosystem/internal/domain/credential"
)

// MinTokenTTL is the least lease a token may have left for readiness to pass.
// IE's renewer wakes at a third of the remaining TTL, so a healthy token is
// far above this; a token this close to expiry would fail activations soon.
const MinTokenTTL = 10 * time.Minute

// maxVaultAnswer bounds what is read of a Vault answer. Metadata and
// capability answers are small; nothing larger is ever needed.
const maxVaultAnswer = 64 << 10

// ReadinessChecker verifies, without reading secret data, that the service's
// Vault token can serve a connector credential (issue #230 deployment gate):
//
//  1. auth/token/lookup-self: the token is accepted and has time left;
//  2. sys/capabilities-self on <mount>/data/<path>: the policy grants read;
//  3. <mount>/metadata/<path>: a current version exists that is neither
//     deleted nor destroyed.
//
// It never requests <mount>/data/<path>, never logs, and keeps nothing between
// calls. A Vault answer body is decoded for the fields above and discarded.
type ReadinessChecker struct {
	addr   string
	token  string
	client *http.Client
	minTTL time.Duration
	now    func() time.Time
}

// NewReadinessChecker returns nil when Vault is not configured.
func NewReadinessChecker(vaultAddr, vaultToken string, client *http.Client) *ReadinessChecker {
	if strings.TrimSpace(vaultAddr) == "" || vaultToken == "" {
		return nil
	}
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	return &ReadinessChecker{
		addr:   strings.TrimRight(vaultAddr, "/"),
		token:  vaultToken,
		client: client,
		minTTL: MinTokenTTL,
		now:    time.Now,
	}
}

// kvPaths splits a connector's logical KV v2 path ("<mount>/<path>") into its
// data and metadata API paths, exactly as Resolve does.
func kvPaths(vaultPath string) (dataPath, metadataPath string, ok bool) {
	mount, rest, found := strings.Cut(strings.TrimLeft(strings.TrimSpace(vaultPath), "/"), "/")
	if !found || mount == "" || rest == "" || strings.Contains(rest, "..") {
		return "", "", false
	}
	return mount + "/data/" + rest, mount + "/metadata/" + rest, true
}

func failed(reason string) domcred.StoreCheck {
	return domcred.StoreCheck{Status: domcred.CheckFailed, Reason: reason}
}

var (
	okCheck         = domcred.StoreCheck{Status: domcred.CheckOK}
	notCheckedCheck = domcred.StoreCheck{Status: domcred.CheckNotChecked, Reason: domcred.ReasonTokenFailed}
)

// CheckReadiness implements domcred.ReadinessChecker.
func (c *ReadinessChecker) CheckReadiness(ctx context.Context, vaultPath string) domcred.StoreReadiness {
	out := domcred.StoreReadiness{Backend: domcred.BackendVault}
	out.Token = c.checkToken(ctx)
	if out.Token.Status != domcred.CheckOK {
		out.Permission, out.Secret = notCheckedCheck, notCheckedCheck
		return out
	}
	if strings.TrimSpace(vaultPath) == "" {
		out.Permission, out.Secret = failed(domcred.ReasonNoPath), failed(domcred.ReasonNoPath)
		return out
	}
	dataPath, metadataPath, ok := kvPaths(vaultPath)
	if !ok {
		out.Permission, out.Secret = failed(domcred.ReasonInvalidPath), failed(domcred.ReasonInvalidPath)
		return out
	}
	out.Permission = c.checkReadCapability(ctx, dataPath)
	out.Secret = c.checkMetadata(ctx, metadataPath)
	return out
}

// do sends one request and returns its status and a bounded body. A transport
// failure is reported as status 0.
func (c *ReadinessChecker) do(ctx context.Context, method, path string, body []byte) (int, []byte) {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.addr+"/v1/"+path, rdr)
	if err != nil {
		return 0, nil
	}
	req.Header.Set("X-Vault-Token", c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return 0, nil
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxVaultAnswer))
	return resp.StatusCode, b
}

// statusReason maps a Vault answer that is not the expected one to a reason.
func statusReason(status int, forbidden string) string {
	switch status {
	case 0:
		return domcred.ReasonVaultUnreachable
	case http.StatusForbidden:
		return forbidden
	case http.StatusServiceUnavailable:
		return domcred.ReasonVaultSealed
	default:
		return domcred.ReasonVaultError
	}
}

func (c *ReadinessChecker) checkToken(ctx context.Context) domcred.StoreCheck {
	status, body := c.do(ctx, http.MethodGet, "auth/token/lookup-self", nil)
	if status != http.StatusOK {
		return failed(statusReason(status, domcred.ReasonTokenRejected))
	}
	var answer struct {
		Data struct {
			TTL int64 `json:"ttl"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &answer) != nil {
		return failed(domcred.ReasonVaultError)
	}
	// A TTL of 0 is a token without expiry (Vault reports ttl 0 for it).
	if answer.Data.TTL < 0 || (answer.Data.TTL > 0 && time.Duration(answer.Data.TTL)*time.Second < c.minTTL) {
		return failed(domcred.ReasonTokenExpiring)
	}
	return okCheck
}

func (c *ReadinessChecker) checkReadCapability(ctx context.Context, dataPath string) domcred.StoreCheck {
	reqBody, _ := json.Marshal(map[string][]string{"paths": {dataPath}})
	status, body := c.do(ctx, http.MethodPost, "sys/capabilities-self", reqBody)
	if status != http.StatusOK {
		return failed(statusReason(status, domcred.ReasonCapabilityDenied))
	}
	caps, ok := capabilitiesFor(body, dataPath)
	if !ok {
		return failed(domcred.ReasonVaultError)
	}
	allowed := false
	for _, cp := range caps {
		switch cp {
		case "deny":
			return failed(domcred.ReasonReadNotPermitted)
		case "read", "root":
			allowed = true
		}
	}
	if !allowed {
		return failed(domcred.ReasonReadNotPermitted)
	}
	return okCheck
}

// capabilitiesFor reads a capabilities-self answer. Vault answers with the
// path as a key (and, for one path, "capabilities"), at the top level and
// under "data" depending on the version.
func capabilitiesFor(body []byte, path string) ([]string, bool) {
	var top map[string]json.RawMessage
	if json.Unmarshal(body, &top) != nil {
		return nil, false
	}
	candidates := []map[string]json.RawMessage{top}
	if raw, ok := top["data"]; ok {
		var data map[string]json.RawMessage
		if json.Unmarshal(raw, &data) == nil {
			candidates = append([]map[string]json.RawMessage{data}, candidates...)
		}
	}
	for _, m := range candidates {
		for _, key := range []string{path, "capabilities"} {
			if raw, ok := m[key]; ok {
				var caps []string
				if json.Unmarshal(raw, &caps) == nil {
					return caps, true
				}
			}
		}
	}
	return nil, false
}

func (c *ReadinessChecker) checkMetadata(ctx context.Context, metadataPath string) domcred.StoreCheck {
	status, body := c.do(ctx, http.MethodGet, metadataPath, nil)
	switch status {
	case http.StatusOK:
	case http.StatusNotFound:
		return failed(domcred.ReasonSecretNotFound)
	default:
		return failed(statusReason(status, domcred.ReasonMetadataNotPermitted))
	}
	var answer struct {
		Data struct {
			CurrentVersion int `json:"current_version"`
			Versions       map[string]struct {
				DeletionTime string `json:"deletion_time"`
				Destroyed    bool   `json:"destroyed"`
			} `json:"versions"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &answer) != nil {
		return failed(domcred.ReasonVaultError)
	}
	if answer.Data.CurrentVersion <= 0 {
		return failed(domcred.ReasonSecretNotFound)
	}
	v, ok := answer.Data.Versions[strconv.Itoa(answer.Data.CurrentVersion)]
	if !ok {
		return failed(domcred.ReasonSecretNotFound)
	}
	if v.Destroyed {
		return failed(domcred.ReasonSecretDestroyed)
	}
	if v.DeletionTime != "" {
		// A deletion_time in the future is a scheduled deletion
		// (delete_version_after): the version is still served until then.
		t, err := time.Parse(time.RFC3339Nano, v.DeletionTime)
		if err != nil || !t.After(c.now()) {
			return failed(domcred.ReasonSecretDeleted)
		}
	}
	return okCheck
}
