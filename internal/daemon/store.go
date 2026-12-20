// Package daemon implements the local single-machine scheduler, atomic JSON
// queue and credentials stores, direct BYOK platform publishers, and Cloud API
// client for leefast-post.
package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	DefaultAPIURL = "https://post.leefast.com"
)

// PostStatus represents the lifecycle state of a local post.
type PostStatus string

const (
	StatusDraft         PostStatus = "draft"
	StatusScheduled     PostStatus = "scheduled"
	StatusPublishing    PostStatus = "publishing"
	StatusPublished     PostStatus = "published"
	StatusPartialFailed PostStatus = "partial_failed"
	StatusFailed        PostStatus = "failed"
)

// TargetStatus represents the delivery state of a single channel target.
type TargetStatus string

const (
	TargetDraft          TargetStatus = "draft"
	TargetPending        TargetStatus = "pending"
	TargetPublished      TargetStatus = "published"
	TargetFailed         TargetStatus = "failed"
	TargetFailedTerminal TargetStatus = "failed_terminal"
)

// CloudAuth holds Cloud API credentials stored locally with 0600 permissions.
type CloudAuth struct {
	APIURL        string    `json:"api_url"`
	Token         string    `json:"token"`
	UserEmail     string    `json:"user_email,omitempty"`
	WorkspaceID   string    `json:"workspace_id,omitempty"`
	WorkspaceName string    `json:"workspace_name,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// LocalChannel holds a locally configured BYOK publishing channel.
type LocalChannel struct {
	ID             string            `json:"id"`
	Provider       string            `json:"provider"`
	Name           string            `json:"name"`
	Handle         string            `json:"handle,omitempty"`
	BaseURL        string            `json:"base_url,omitempty"`
	Token          string            `json:"token,omitempty"`
	Secret         string            `json:"secret,omitempty"`
	Username       string            `json:"username,omitempty"`
	Password       string            `json:"password,omitempty"`
	ChatID         string            `json:"chat_id,omitempty"`
	ConsumerKey    string            `json:"consumer_key,omitempty"`
	ConsumerSecret string            `json:"consumer_secret,omitempty"`
	AccessToken    string            `json:"access_token,omitempty"`
	AccessSecret   string            `json:"access_secret,omitempty"`
	Extra          map[string]string `json:"extra,omitempty"`
	CreatedAt      time.Time         `json:"created_at"`
}

// RedactedChannel is a safe display view with secrets omitted.
type RedactedChannel struct {
	ID        string    `json:"id"`
	Provider  string    `json:"provider"`
	Name      string    `json:"name"`
	Handle    string    `json:"handle,omitempty"`
	BaseURL   string    `json:"base_url,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Redacted returns a secret-free copy of ch.
func (ch LocalChannel) Redacted() RedactedChannel {
	return RedactedChannel{
		ID:        ch.ID,
		Provider:  ch.Provider,
		Name:      ch.Name,
		Handle:    ch.Handle,
		BaseURL:   ch.BaseURL,
		CreatedAt: ch.CreatedAt,
	}
}

// CredentialsFile stores cloud auth and local BYOK channel configs.
type CredentialsFile struct {
	Cloud    *CloudAuth     `json:"cloud,omitempty"`
	Channels []LocalChannel `json:"channels,omitempty"`
}

// TargetJob tracks per-channel delivery, partial retry, and thread checkpoints.
type TargetJob struct {
	ChannelID               string       `json:"channel_id"`
	Provider                string       `json:"provider"`
	Content                 string       `json:"content,omitempty"`
	ThreadSegments          []string     `json:"thread_segments,omitempty"`
	Status                  TargetStatus `json:"status"`
	Attempts                int          `json:"attempts"`
	LastPublishedSegmentIdx int          `json:"last_published_segment_idx"` // -1 means none published yet
	LastPublishedRemoteID   string       `json:"last_published_remote_id,omitempty"`
	RemoteIDs               []string     `json:"remote_ids,omitempty"`
	RemoteURL               string       `json:"remote_url,omitempty"`
	LastError               string       `json:"last_error,omitempty"`
	NextRetryAt             *time.Time   `json:"next_retry_at,omitempty"`
	PublishedAt             *time.Time   `json:"published_at,omitempty"`
}

// LocalPost represents a post in the local queue.
type LocalPost struct {
	ID              string      `json:"id"`
	Title           string      `json:"title,omitempty"`
	MasterContent   string      `json:"master_content"`
	FirstReply      string      `json:"first_reply,omitempty"`
	MediaPaths      []string    `json:"media_paths,omitempty"`
	Mode            string      `json:"mode"` // draft, schedule, publish_now
	Status          PostStatus  `json:"status"`
	ScheduledAt     *time.Time  `json:"scheduled_at,omitempty"`
	JitterSeconds   int         `json:"jitter_seconds,omitempty"`
	ExactLaunchMode bool        `json:"exact_launch_mode,omitempty"`
	Targets         []TargetJob `json:"targets"`
	CreatedAt       time.Time   `json:"created_at"`
	UpdatedAt       time.Time   `json:"updated_at"`
}

// ChannelHealth tracks cooldown and circuit-breaker state for a channel.
type ChannelHealth struct {
	LastPublishedAt     *time.Time `json:"last_published_at,omitempty"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
	CircuitOpen         bool       `json:"circuit_open"`
	LastError           string     `json:"last_error,omitempty"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

// QueueFile is the root persisted state in ~/.leefast-post/queue.json.
type QueueFile struct {
	Posts         []LocalPost               `json:"posts,omitempty"`
	ChannelStates map[string]*ChannelHealth `json:"channel_states,omitempty"`
}

// Store manages atomic 0600 JSON files for queue and credentials.
type Store struct {
	homeDir string
	mu      sync.Mutex
}

// DefaultHomeDir resolves ~/.leefast-post or $LEEFAST_POST_HOME.
func DefaultHomeDir() (string, error) {
	if env := strings.TrimSpace(os.Getenv("LEEFAST_POST_HOME")); env != "" {
		return env, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".leefast-post"), nil
}

// NewStore opens or initializes a Store at homeDir.
func NewStore(homeDir string) (*Store, error) {
	if strings.TrimSpace(homeDir) == "" {
		var err error
		homeDir, err = DefaultHomeDir()
		if err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(homeDir, 0o700); err != nil {
		return nil, fmt.Errorf("create store dir: %w", err)
	}
	return &Store{homeDir: homeDir}, nil
}

// HomeDir returns the directory backing this Store.
func (s *Store) HomeDir() string {
	return s.homeDir
}

func (s *Store) queuePath() string {
	return filepath.Join(s.homeDir, "queue.json")
}

func (s *Store) credentialsPath() string {
	return filepath.Join(s.homeDir, "credentials.json")
}

func (s *Store) lockPath() string {
	return filepath.Join(s.homeDir, ".store.lock")
}

func (s *Store) withLock(fn func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := os.MkdirAll(s.homeDir, 0o700); err != nil {
		return err
	}
	lf, err := os.OpenFile(s.lockPath(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lf.Close()

	if err := lockFile(lf); err != nil {
		return err
	}
	defer func() { _ = unlockFile(lf) }()
	return fn()
}

// LoadCredentials reads credentials.json (returning an empty struct if absent).
func (s *Store) LoadCredentials() (CredentialsFile, error) {
	var creds CredentialsFile
	err := s.withLock(func() error {
		var loadErr error
		creds, loadErr = s.readCredentialsUnlocked()
		return loadErr
	})
	return creds, err
}

// UpdateCredentials performs an atomic locked read-modify-write on credentials.json.
func (s *Store) UpdateCredentials(fn func(*CredentialsFile) error) (CredentialsFile, error) {
	var creds CredentialsFile
	err := s.withLock(func() error {
		var err error
		creds, err = s.readCredentialsUnlocked()
		if err != nil {
			return err
		}
		if err := fn(&creds); err != nil {
			return err
		}
		return writeJSONAtomic0600(s.credentialsPath(), creds)
	})
	return creds, err
}

// LoadQueue reads queue.json (returning an empty struct if absent).
func (s *Store) LoadQueue() (QueueFile, error) {
	var q QueueFile
	err := s.withLock(func() error {
		var loadErr error
		q, loadErr = s.readQueueUnlocked()
		return loadErr
	})
	return q, err
}

// UpdateQueue performs an atomic locked read-modify-write on queue.json.
func (s *Store) UpdateQueue(fn func(*QueueFile) error) (QueueFile, error) {
	var q QueueFile
	err := s.withLock(func() error {
		var err error
		q, err = s.readQueueUnlocked()
		if err != nil {
			return err
		}
		if q.ChannelStates == nil {
			q.ChannelStates = make(map[string]*ChannelHealth)
		}
		if err := fn(&q); err != nil {
			return err
		}
		return writeJSONAtomic0600(s.queuePath(), q)
	})
	return q, err
}

func (s *Store) readCredentialsUnlocked() (CredentialsFile, error) {
	var creds CredentialsFile
	data, err := os.ReadFile(s.credentialsPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return creds, nil
		}
		return creds, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return creds, nil
	}
	if err := json.Unmarshal(data, &creds); err != nil {
		return creds, fmt.Errorf("parse credentials.json: %w", err)
	}
	return creds, nil
}

func (s *Store) readQueueUnlocked() (QueueFile, error) {
	q := QueueFile{ChannelStates: make(map[string]*ChannelHealth)}
	data, err := os.ReadFile(s.queuePath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return q, nil
		}
		return q, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return q, nil
	}
	if err := json.Unmarshal(data, &q); err != nil {
		return q, fmt.Errorf("parse queue.json: %w", err)
	}
	if q.ChannelStates == nil {
		q.ChannelStates = make(map[string]*ChannelHealth)
	}
	return q, nil
}

func writeJSONAtomic0600(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	tmpName = ""
	return nil
}

// NewID generates a compact random hex identifier with prefix.
func NewID(prefix string) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	}
	return prefix + "_" + hex.EncodeToString(b[:])
}

// RedactSecrets masks sensitive credential strings from error/log text.
func RedactSecrets(msg string, ch LocalChannel) string {
	for _, secret := range []string{ch.Token, ch.Secret, ch.Password, ch.ConsumerSecret, ch.AccessSecret, ch.AccessToken} {
		if len(secret) >= 6 {
			msg = strings.ReplaceAll(msg, secret, "[REDACTED]")
		}
	}
	return msg
}
