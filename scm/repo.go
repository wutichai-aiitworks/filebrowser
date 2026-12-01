package scm

import (
	"net/mail"
	"path"
	"strings"
	"time"
	"unicode"
)

// Pull strategies.
const (
	PullMerge  = "merge"
	PullRebase = "rebase"
	PullFFOnly = "ff-only"
)

// Repo is a registered repository folder.
type Repo struct {
	ID          uint      `storm:"id,increment" json:"id"`
	Name        string    `storm:"unique" json:"name"`
	Path        string    `storm:"unique" json:"path"` // slash path relative to the server root
	TokenID     uint      `json:"tokenId"`
	AuthorName  string    `json:"authorName"`
	AuthorEmail string    `json:"authorEmail"`
	PullMode    string    `json:"pullMode"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

func cleanText(s string, max int) (string, bool) {
	s = strings.TrimSpace(s)
	if len(s) > max {
		return "", false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return "", false
		}
	}
	return s, true
}

// CleanRepoPath normalises a folder path relative to the server root.
func CleanRepoPath(p string) (string, error) {
	if strings.ContainsRune(p, 0) || strings.Contains(p, "\\") {
		return "", invalid("invalid folder path")
	}
	c := path.Clean("/" + strings.TrimSpace(p))
	if c == "/" {
		return "", invalid("choose a folder below the root, not the root itself")
	}
	for _, seg := range strings.Split(c, "/") {
		if seg == ".git" {
			return "", invalid("the folder must not be inside .git")
		}
	}
	return c, nil
}

// Normalize validates r in place.
func (r *Repo) Normalize() error {
	name, ok := cleanText(r.Name, 80)
	if !ok || name == "" {
		return invalid("name is required (max 80 characters, no control characters)")
	}
	r.Name = name
	p, err := CleanRepoPath(r.Path)
	if err != nil {
		return err
	}
	r.Path = p
	if r.AuthorName, ok = cleanText(r.AuthorName, 120); !ok {
		return invalid("author name is invalid")
	}
	if r.AuthorEmail, ok = cleanText(r.AuthorEmail, 200); !ok {
		return invalid("author email is invalid")
	}
	if r.AuthorEmail != "" {
		if a, err := mail.ParseAddress(r.AuthorEmail); err != nil || a.Address != r.AuthorEmail {
			return invalid("author email is not a valid address")
		}
	}
	switch r.PullMode {
	case "":
		r.PullMode = PullMerge
	case PullMerge, PullRebase, PullFFOnly:
	default:
		return invalid("pull mode must be merge, rebase or ff-only")
	}
	return nil
}

// Token is a sealed HTTPS access token (for example a GitHub fine-grained
// personal access token). Never render a *Token; use View.
type Token struct {
	ID        uint      `storm:"id,increment" json:"id"`
	Name      string    `storm:"unique" json:"name"`
	Host      string    `json:"host"`
	Username  string    `json:"username"`
	TokenBox  []byte    `json:"tokenBox"`
	Hint      string    `json:"hint"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// TokenView is the secret-free API form of a Token.
type TokenView struct {
	ID        uint      `json:"id"`
	Name      string    `json:"name"`
	Host      string    `json:"host"`
	Username  string    `json:"username"`
	Hint      string    `json:"hint"`
	UsedBy    []uint    `json:"usedBy"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// View returns the API form.
func (t *Token) View(usedBy []uint) TokenView {
	if usedBy == nil {
		usedBy = []uint{}
	}
	return TokenView{ID: t.ID, Name: t.Name, Host: t.Host, Username: t.Username, Hint: t.Hint, UsedBy: usedBy, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt}
}

// tokenField is the AAD field name; distinct from every remote.* field so a
// sealed token can never be swapped into an SSH credential slot or back.
const tokenField = "scm-token"

// Normalize validates t's public fields.
func (t *Token) Normalize() error {
	name, ok := cleanText(t.Name, 80)
	if !ok || name == "" {
		return invalid("token name is required (max 80 characters)")
	}
	t.Name = name
	h := strings.ToLower(strings.TrimSpace(t.Host))
	if h == "" {
		h = "github.com"
	}
	if strings.ContainsAny(h, "/:@ *?#") {
		return invalid("host must be a plain host name such as github.com")
	}
	t.Host = h
	u, ok := cleanText(t.Username, 100)
	if !ok || strings.ContainsAny(u, ":@ ") {
		return invalid("username is invalid")
	}
	if u == "" {
		u = "x-access-token"
	}
	t.Username = u
	return nil
}

// ── persistence ──────────────────────────────────────────────────────────

// RepoStore persists repositories.
type RepoStore interface {
	All() ([]*Repo, error)
	Get(id uint) (*Repo, error)
	Save(r *Repo) error
	Delete(id uint) error
}

// TokenStore persists tokens.
type TokenStore interface {
	All() ([]*Token, error)
	Get(id uint) (*Token, error)
	Save(t *Token) error
	Delete(id uint) error
}

// Repos wraps a RepoStore with validation and timestamps.
type Repos struct{ back RepoStore }

// NewRepos returns Repos over back.
func NewRepos(back RepoStore) *Repos { return &Repos{back: back} }

func (s *Repos) All() ([]*Repo, error)      { return s.back.All() }
func (s *Repos) Get(id uint) (*Repo, error) { return s.back.Get(id) }
func (s *Repos) Delete(id uint) error       { return s.back.Delete(id) }

// Save validates and persists r.
func (s *Repos) Save(r *Repo) error {
	if err := r.Normalize(); err != nil {
		return err
	}
	now := time.Now().UTC()
	if r.CreatedAt.IsZero() {
		r.CreatedAt = now
	}
	r.UpdatedAt = now
	return s.back.Save(r)
}

// Tokens wraps a TokenStore with validation and timestamps.
type Tokens struct{ back TokenStore }

// NewTokens returns Tokens over back.
func NewTokens(back TokenStore) *Tokens { return &Tokens{back: back} }

func (s *Tokens) All() ([]*Token, error)      { return s.back.All() }
func (s *Tokens) Get(id uint) (*Token, error) { return s.back.Get(id) }
func (s *Tokens) Delete(id uint) error        { return s.back.Delete(id) }

// Save validates and persists t.
func (s *Tokens) Save(t *Token) error {
	if err := t.Normalize(); err != nil {
		return err
	}
	now := time.Now().UTC()
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}
	t.UpdatedAt = now
	return s.back.Save(t)
}

// SealToken stores secret in t (t.ID must be set: the AAD binds to it).
func (c *Config) SealToken(t *Token, secret string) error {
	if c.sealer == nil {
		return invalid("storing tokens needs a secret key: set FB_GIT_SECRET_KEY_FILE (or FB_REMOTES_SECRET_KEY_FILE)")
	}
	secret = strings.TrimSpace(secret)
	if secret == "" || len(secret) > 1024 || strings.ContainsAny(secret, " \t\r\n\x00") {
		return invalid("token is empty or malformed")
	}
	box, err := c.sealer.Seal(t.ID, tokenField, []byte(secret))
	if err != nil {
		return err
	}
	t.TokenBox = box
	if len(secret) > 8 {
		t.Hint = secret[:4] + "…" + secret[len(secret)-4:]
	} else {
		t.Hint = "…"
	}
	return nil
}

// OpenToken returns the plaintext token.
func (c *Config) OpenToken(t *Token) (string, error) {
	if c.sealer == nil || len(t.TokenBox) == 0 {
		return "", ErrNoToken
	}
	b, err := c.sealer.Open(t.ID, tokenField, t.TokenBox)
	if err != nil {
		return "", ErrNoToken
	}
	return string(b), nil
}
