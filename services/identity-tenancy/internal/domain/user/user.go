package user

import (
	"errors"
	"regexp"
	"time"
	"unicode/utf8"
)

// Domain States for User
const (
	UserStateRegistered = "Registered"
	UserStateActive     = "Active"
	UserStateSuspended  = "Suspended"
	UserStateTerminated = "Terminated"
)

// Domain States for ServiceAccount
const (
	SAStateActive     = "Active"
	SAStateSuspended  = "Suspended"
	SAStateTerminated = "Terminated"
)

// Domain States for APIKey
const (
	APIKeyStateActive  = "Active"
	APIKeyStateRevoked = "Revoked"
	APIKeyStateExpired = "Expired"
)

// Domain Errors
var (
	ErrInvalidUserState      = errors.New("invalid user state transition")
	ErrInvalidSAState        = errors.New("invalid service account state transition")
	ErrInvalidAPIKeyState    = errors.New("invalid api key state transition")
	ErrInvalidEmail          = errors.New("invalid email address format")
	ErrInvalidNameLength     = errors.New("full name must be between 2 and 100 characters")
	ErrMissingCredentialID   = errors.New("credential ID is mandatory when user transitions past Registered")
	ErrInvalidSAName         = errors.New("service account technical name must match alphanumeric, hyphens, and underscores only")
	ErrAPIKeyExpired         = errors.New("api key has expired")
	ErrAPIKeyRevoked         = errors.New("api key has been revoked and cannot be modified")
	ErrPasswordHistoryMatch  = errors.New("new password cannot match any of the last 5 password history entries")
	ErrPasswordTooShort      = errors.New("Password must be at least 12 characters.")
	ErrPasswordTooLong       = errors.New("Password must be at most 72 characters.")
	ErrAccountLocked         = errors.New("credential is locked due to consecutive authentication failures")
)

// Domain Events
type IdentityEvent struct {
	IdentityID   string    `json:"identity_id"`
	TenantID     string    `json:"tenant_id,omitempty"`
	BrandID      string    `json:"brand_id,omitempty"`
	EventType    string    `json:"event_type"`
	Email        string    `json:"email,omitempty"`
	CredentialID string    `json:"credential_id,omitempty"`
	Reason       string    `json:"reason,omitempty"`
	Timestamp    time.Time `json:"timestamp"`
}

var emailRegex = regexp.MustCompile(`^[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}$`)
var saNameRegex = regexp.MustCompile(`^[a-z0-9-_]+$`)

// Validate User
func (u *User) Validate() error {
	if u.ID == "" {
		return errors.New("user ID is required")
	}
	if u.TenantID == "" {
		return errors.New("tenant ID is required")
	}
	if !emailRegex.MatchString(u.Email) {
		return ErrInvalidEmail
	}
	if len(u.FullName) < 2 || len(u.FullName) > 100 {
		return ErrInvalidNameLength
	}
	if u.Status != UserStateRegistered && u.CredentialID == "" {
		return ErrMissingCredentialID
	}
	return nil
}

// User Actions and State Transitions
func (u *User) Register(id, tenantID, brandID, email, name string) (*IdentityEvent, error) {
	u.ID = id
	u.TenantID = tenantID
	u.BrandID = brandID
	u.Email = email
	u.FullName = name
	u.Status = UserStateRegistered
	u.Version = 1
	u.CreatedAt = time.Now().UTC()

	if err := u.Validate(); err != nil {
		return nil, err
	}

	return &IdentityEvent{
		IdentityID: u.ID,
		TenantID:   u.TenantID,
		BrandID:    u.BrandID,
		EventType:  "UserRegistered",
		Email:      u.Email,
		Timestamp:  u.CreatedAt,
	}, nil
}

func (u *User) Activate(credentialID string) (*IdentityEvent, error) {
	if u.Status != UserStateRegistered && u.Status != UserStateSuspended {
		return nil, ErrInvalidUserState
	}
	if credentialID == "" {
		return nil, ErrMissingCredentialID
	}

	u.CredentialID = credentialID
	u.Status = UserStateActive

	if err := u.Validate(); err != nil {
		return nil, err
	}

	return &IdentityEvent{
		IdentityID:   u.ID,
		TenantID:     u.TenantID,
		BrandID:      u.BrandID,
		EventType:    "UserActivated",
		CredentialID: u.CredentialID,
		Timestamp:    time.Now().UTC(),
	}, nil
}

func (u *User) Suspend(reason string) (*IdentityEvent, error) {
	if u.Status != UserStateActive {
		return nil, ErrInvalidUserState
	}

	u.Status = UserStateSuspended

	return &IdentityEvent{
		IdentityID: u.ID,
		TenantID:   u.TenantID,
		EventType:  "UserSuspended",
		Reason:     reason,
		Timestamp:  time.Now().UTC(),
	}, nil
}

func (u *User) Unlock() (*IdentityEvent, error) {
	if u.Status != UserStateSuspended {
		return nil, ErrInvalidUserState
	}

	u.Status = UserStateActive

	return &IdentityEvent{
		IdentityID: u.ID,
		TenantID:   u.TenantID,
		EventType:  "UserUnlocked",
		Timestamp:  time.Now().UTC(),
	}, nil
}

func (u *User) Terminate() (*IdentityEvent, error) {
	if u.Status == UserStateTerminated {
		return nil, ErrInvalidUserState
	}

	u.Status = UserStateTerminated
	// GDPR compliance: Anonymize user profile values upon termination
	u.Email = "deleted-" + u.ID + "@zoikonex.internal"
	u.FullName = "Anonymized User"
	u.CredentialID = ""

	return &IdentityEvent{
		IdentityID: u.ID,
		TenantID:   u.TenantID,
		EventType:  "UserTerminated",
		Timestamp:  time.Now().UTC(),
	}, nil
}

// ServiceAccount Actions and State Transitions
func (sa *ServiceAccount) Validate() error {
	if sa.ID == "" {
		return errors.New("service account ID is required")
	}
	if sa.TenantID == "" {
		return errors.New("tenant ID is required")
	}
	if !saNameRegex.MatchString(sa.TechnicalName) {
		return ErrInvalidSAName
	}
	return nil
}

func (sa *ServiceAccount) Create(id, tenantID, brandID, techName, description string) (*IdentityEvent, error) {
	sa.ID = id
	sa.TenantID = tenantID
	sa.BrandID = brandID
	sa.TechnicalName = techName
	sa.Description = description
	sa.Status = SAStateActive
	sa.Version = 1
	sa.CreatedAt = time.Now().UTC()

	if err := sa.Validate(); err != nil {
		return nil, err
	}

	return &IdentityEvent{
		IdentityID: sa.ID,
		TenantID:   sa.TenantID,
		BrandID:    sa.BrandID,
		EventType:  "ServiceAccountCreated",
		Timestamp:  sa.CreatedAt,
	}, nil
}

func (sa *ServiceAccount) Suspend() (*IdentityEvent, error) {
	if sa.Status != SAStateActive {
		return nil, ErrInvalidSAState
	}

	sa.Status = SAStateSuspended

	return &IdentityEvent{
		IdentityID: sa.ID,
		TenantID:   sa.TenantID,
		EventType:  "ServiceAccountSuspended",
		Timestamp:  time.Now().UTC(),
	}, nil
}

func (sa *ServiceAccount) Reactivate() (*IdentityEvent, error) {
	if sa.Status != SAStateSuspended {
		return nil, ErrInvalidSAState
	}

	sa.Status = SAStateActive

	return &IdentityEvent{
		IdentityID: sa.ID,
		TenantID:   sa.TenantID,
		EventType:  "ServiceAccountReactivated",
		Timestamp:  time.Now().UTC(),
	}, nil
}

func (sa *ServiceAccount) Terminate() (*IdentityEvent, error) {
	if sa.Status == SAStateTerminated {
		return nil, ErrInvalidSAState
	}

	sa.Status = SAStateTerminated

	return &IdentityEvent{
		IdentityID: sa.ID,
		TenantID:   sa.TenantID,
		EventType:  "ServiceAccountTerminated",
		Timestamp:  time.Now().UTC(),
	}, nil
}

// APIKey Actions
func (key *APIKey) Issue(saID string, prefix string, hash string, expiresAt time.Time) error {
	if saID == "" {
		return errors.New("service account ID is required")
	}
	if len(prefix) != 8 {
		return errors.New("API key prefix must be exactly 8 characters")
	}
	if hash == "" {
		return errors.New("API key token hash is required")
	}
	maxExpiry := time.Now().AddDate(1, 0, 0) // cap key lifespan to max 365 days
	if expiresAt.After(maxExpiry) {
		return errors.New("key expiration cannot exceed a maximum duration of 365 days")
	}

	key.ServiceAccountID = saID
	key.TokenPrefix = prefix
	key.TokenHash = hash
	key.ExpiresAt = expiresAt
	key.Status = APIKeyStateActive
	key.CreatedAt = time.Now().UTC()

	return nil
}

func (key *APIKey) Revoke() error {
	if key.Status == APIKeyStateRevoked {
		return ErrAPIKeyRevoked
	}
	key.Status = APIKeyStateRevoked
	return nil
}

func (key *APIKey) CheckExpired() bool {
	if key.Status == APIKeyStateActive && time.Now().UTC().After(key.ExpiresAt) {
		key.Status = APIKeyStateExpired
		return true
	}
	return key.Status == APIKeyStateExpired
}

// Authenticator locking and password validation rules
func (auth *Authenticator) Bind(id, identityID, pHash, mfaSecret string) (*IdentityEvent, error) {
	auth.ID = id
	auth.IdentityID = identityID
	auth.PasswordHash = pHash
	auth.MFASecret = mfaSecret
	auth.FailureCount = 0
	auth.CreatedAt = time.Now().UTC()

	return &IdentityEvent{
		IdentityID:   auth.IdentityID,
		CredentialID: auth.ID,
		EventType:    "CredentialInitialized",
		Timestamp:    auth.CreatedAt,
	}, nil
}

func (auth *Authenticator) RecordFailure() (*IdentityEvent, error) {
	if auth.LockedUntil != nil && time.Now().UTC().Before(*auth.LockedUntil) {
		return nil, ErrAccountLocked
	}

	auth.FailureCount++
	if auth.FailureCount >= 5 {
		lockDuration := 30 * time.Minute // 30 minutes lockout
		lockedTime := time.Now().UTC().Add(lockDuration)
		auth.LockedUntil = &lockedTime

		return &IdentityEvent{
			IdentityID:   auth.IdentityID,
			CredentialID: auth.ID,
			EventType:    "CredentialLocked",
			Reason:       "consecutive authentication failures count exceeded",
			Timestamp:    time.Now().UTC(),
		}, nil
	}

	return nil, nil
}

func (auth *Authenticator) ResetFailure() {
	auth.FailureCount = 0
	auth.LockedUntil = nil
}

func (auth *Authenticator) UpdatePassword(newHash string) error {
	for _, history := range auth.PasswordHistory {
		if history.PasswordHash == newHash {
			return ErrPasswordHistoryMatch
		}
	}

	auth.PasswordHash = newHash
	auth.ResetFailure()
	auth.EndSessions() // whoever signed in with the old one signs in again
	return nil
}

// EndSessions refuses every session that signed in before now.
func (auth *Authenticator) EndSessions() {
	now := time.Now().UTC()
	auth.SessionsValidAfter = &now
}

// SessionValid reports whether a session that signed in at a moment may go on.
func (auth *Authenticator) SessionValid(signedInAt time.Time) bool {
	return auth == nil || auth.SessionsValidAfter == nil || signedInAt.After(*auth.SessionsValidAfter)
}

// CheckNewPassword is the rule for every password a person chooses. The upper
// limit is bcrypt's, which reads no more than 72 bytes.
func CheckNewPassword(password string) error {
	if utf8.RuneCountInString(password) < 12 {
		return ErrPasswordTooShort
	}
	if len(password) > 72 {
		return ErrPasswordTooLong
	}
	return nil
}
