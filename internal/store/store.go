package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"mygo-comic/internal/model"
)

const (
	stateFileName = "state.json"
	maxHistory    = 100
)

type persistedState struct {
	Servers        []model.ServerConfig            `json:"servers"`
	PinnedFolders  []model.PinnedFolder            `json:"pinnedFolders"`
	Prefs          model.UserPrefs                 `json:"prefs"`
	Progress       map[string]model.ProgressRecord `json:"progress"`
	ParentProgress map[string]model.ParentProgress `json:"parentProgress"`
	History        []model.ProgressRecord          `json:"history"`
}

// Store is a thread-safe, zero-CGO persistent JSON state store with atomic saves.
type Store struct {
	mu       sync.RWMutex
	dataDir  string
	filePath string
	state    persistedState
}

// NewStore opens or initializes the state store in dataDir.
// If state.json does not exist, it seeds default preferences and the default PC-Alist server.
func NewStore(dataDir string) (*Store, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("store: dataDir must not be empty")
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("store: create dataDir: %w", err)
	}

	s := &Store{
		dataDir:  dataDir,
		filePath: filepath.Join(dataDir, stateFileName),
	}

	data, err := os.ReadFile(s.filePath)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("store: read state: %w", err)
		}
		s.state = defaultSeedState()
		if err := s.saveLocked(); err != nil {
			return nil, fmt.Errorf("store: write initial state: %w", err)
		}
		return s, nil
	}

	if len(data) > 0 {
		if err := json.Unmarshal(data, &s.state); err != nil {
			return nil, fmt.Errorf("store: decode state: %w", err)
		}
		var probe struct {
			Prefs *struct {
				SliderPinned *bool `json:"sliderPinned"`
			} `json:"prefs"`
		}
		if err := json.Unmarshal(data, &probe); err == nil {
			if probe.Prefs == nil {
				s.state.Prefs = model.DefaultPrefs()
			} else if probe.Prefs.SliderPinned == nil {
				s.state.Prefs.SliderPinned = model.DefaultPrefs().SliderPinned
			}
		}
	}
	s.ensureInitializedLocked()
	return s, nil
}

func defaultSeedState() persistedState {
	prefs := model.DefaultPrefs()
	prefs.ActiveServerID = model.LocalServerID

	return persistedState{
		Servers:        make([]model.ServerConfig, 0),
		PinnedFolders:  make([]model.PinnedFolder, 0),
		Prefs:          prefs,
		Progress:       make(map[string]model.ProgressRecord),
		ParentProgress: make(map[string]model.ParentProgress),
		History:        make([]model.ProgressRecord, 0),
	}
}

func (s *Store) ensureInitializedLocked() {
	if s.state.Servers == nil {
		s.state.Servers = make([]model.ServerConfig, 0)
	}
	if s.state.PinnedFolders == nil {
		s.state.PinnedFolders = make([]model.PinnedFolder, 0)
	}
	if s.state.Progress == nil {
		s.state.Progress = make(map[string]model.ProgressRecord)
	}
	if s.state.ParentProgress == nil {
		s.state.ParentProgress = make(map[string]model.ParentProgress)
	}
	if s.state.History == nil {
		s.state.History = make([]model.ProgressRecord, 0)
	}
	s.state.Prefs = normalizePrefDefaults(s.state.Prefs)
}

func normalizePrefDefaults(p model.UserPrefs) model.UserPrefs {
	defs := model.DefaultPrefs()
	if p.ThemeMode == "" {
		p.ThemeMode = defs.ThemeMode
	}
	if p.ViewMode == "" {
		p.ViewMode = defs.ViewMode
	}
	if p.FitMode == "" {
		p.FitMode = defs.FitMode
	}
	if p.SortBy == "" {
		p.SortBy = defs.SortBy
	}
	return p
}

// ListServers returns a copy of all configured WebDAV servers.
func (s *Store) ListServers() []model.ServerConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]model.ServerConfig, len(s.state.Servers))
	copy(out, s.state.Servers)
	return out
}

// GetServer returns a server config by ID.
func (s *Store) GetServer(id string) (model.ServerConfig, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, srv := range s.state.Servers {
		if srv.ID == id {
			return srv, true
		}
	}
	return model.ServerConfig{}, false
}

// SaveServer normalizes and persists a server config, creating an ID if empty or updating an existing entry.
func (s *Store) SaveServer(cfg model.ServerConfig) (model.ServerConfig, error) {
	cfg.ID = strings.TrimSpace(cfg.ID)
	cfg.Name = strings.TrimSpace(cfg.Name)
	cfg.BaseURL = normalizeBaseURL(cfg.BaseURL)
	cfg.RootPath = model.CleanRemotePath(cfg.RootPath)

	s.mu.Lock()
	defer s.mu.Unlock()

	if cfg.ID == "" {
		cfg.ID = s.generateUniqueServerIDLocked()
	}

	prevServers := make([]model.ServerConfig, len(s.state.Servers))
	copy(prevServers, s.state.Servers)

	updated := false
	for i := range s.state.Servers {
		if s.state.Servers[i].ID == cfg.ID {
			s.state.Servers[i] = cfg
			updated = true
			break
		}
	}
	if !updated {
		s.state.Servers = append(s.state.Servers, cfg)
	}

	if err := s.saveLocked(); err != nil {
		s.state.Servers = prevServers
		return model.ServerConfig{}, err
	}
	return cfg, nil
}

// DeleteServer removes a server config by ID and updates ActiveServerID if needed.
func (s *Store) DeleteServer(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i, srv := range s.state.Servers {
		if srv.ID == id {
			idx = i
			break
		}
	}
	if idx == -1 {
		return nil
	}

	prevServers := make([]model.ServerConfig, len(s.state.Servers))
	copy(prevServers, s.state.Servers)
	prevActive := s.state.Prefs.ActiveServerID

	s.state.Servers = append(s.state.Servers[:idx], s.state.Servers[idx+1:]...)
	if s.state.Prefs.ActiveServerID == id {
		if len(s.state.Servers) > 0 {
			s.state.Prefs.ActiveServerID = s.state.Servers[0].ID
		} else {
			s.state.Prefs.ActiveServerID = ""
		}
	}

	if err := s.saveLocked(); err != nil {
		s.state.Servers = prevServers
		s.state.Prefs.ActiveServerID = prevActive
		return err
	}
	return nil
}

// SaveProgress saves chapter progress, updates parent folder progress, and prepends to recent history.
func (s *Store) SaveProgress(rec model.ProgressRecord) error {
	rec.BookPath = model.CleanRemotePath(rec.BookPath)
	if rec.ParentPath == "" {
		rec.ParentPath = model.ParentRemotePath(rec.BookPath)
	} else {
		rec.ParentPath = model.CleanRemotePath(rec.ParentPath)
	}
	if rec.UpdatedAt == 0 {
		rec.UpdatedAt = time.Now().UnixMilli()
	}

	progKey := progressKey(rec.ServerID, rec.BookPath)
	parentKey := progressKey(rec.ServerID, rec.ParentPath)

	s.mu.Lock()
	defer s.mu.Unlock()

	prevProg, hadProg := s.state.Progress[progKey]
	prevParent, hadParent := s.state.ParentProgress[parentKey]
	prevHistory := make([]model.ProgressRecord, len(s.state.History))
	copy(prevHistory, s.state.History)

	s.state.Progress[progKey] = rec

	if rec.ParentPath != "" {
		s.state.ParentProgress[parentKey] = model.ParentProgress{
			ServerID:     rec.ServerID,
			ParentPath:   rec.ParentPath,
			LastBookPath: rec.BookPath,
			LastTitle:    rec.Title,
			LastPage:     rec.Page,
			TotalPages:   rec.TotalPages,
			UpdatedAt:    rec.UpdatedAt,
		}
	}

	newHistory := make([]model.ProgressRecord, 0, min(len(s.state.History)+1, maxHistory))
	newHistory = append(newHistory, rec)
	for _, h := range s.state.History {
		if h.ServerID == rec.ServerID && model.CleanRemotePath(h.BookPath) == rec.BookPath {
			continue
		}
		newHistory = append(newHistory, h)
		if len(newHistory) >= maxHistory {
			break
		}
	}
	s.state.History = newHistory

	if err := s.saveLocked(); err != nil {
		if hadProg {
			s.state.Progress[progKey] = prevProg
		} else {
			delete(s.state.Progress, progKey)
		}
		if rec.ParentPath != "" {
			if hadParent {
				s.state.ParentProgress[parentKey] = prevParent
			} else {
				delete(s.state.ParentProgress, parentKey)
			}
		}
		s.state.History = prevHistory
		return err
	}
	return nil
}

// GetProgress returns the saved progress for a specific chapter/book.
func (s *Store) GetProgress(serverID, bookPath string) (model.ProgressRecord, bool) {
	key := progressKey(serverID, model.CleanRemotePath(bookPath))

	s.mu.RLock()
	defer s.mu.RUnlock()

	rec, ok := s.state.Progress[key]
	return rec, ok
}

// GetParentProgress returns the last-read child chapter progress for a parent directory.
func (s *Store) GetParentProgress(serverID, parentPath string) (model.ParentProgress, bool) {
	key := progressKey(serverID, model.CleanRemotePath(parentPath))

	s.mu.RLock()
	defer s.mu.RUnlock()

	rec, ok := s.state.ParentProgress[key]
	return rec, ok
}

// GetAllProgressForServer returns all chapter progress records for serverID, keyed by normalized bookPath.
func (s *Store) GetAllProgressForServer(serverID string) map[string]model.ProgressRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make(map[string]model.ProgressRecord)
	for _, rec := range s.state.Progress {
		if rec.ServerID == serverID {
			out[model.CleanRemotePath(rec.BookPath)] = rec
		}
	}
	return out
}

// GetHistory returns up to limit recent reading history items, newest first.
// If limit <= 0, all stored history items are returned.
func (s *Store) GetHistory(limit int) []model.ProgressRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()

	n := len(s.state.History)
	if limit > 0 && limit < n {
		n = limit
	}
	out := make([]model.ProgressRecord, n)
	copy(out, s.state.History[:n])
	return out
}

// ListPinned returns pinned folders filtered by serverID (or all if serverID == "").
func (s *Store) ListPinned(serverID string) []model.PinnedFolder {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if serverID == "" {
		out := make([]model.PinnedFolder, len(s.state.PinnedFolders))
		copy(out, s.state.PinnedFolders)
		return out
	}
	out := make([]model.PinnedFolder, 0)
	for _, pf := range s.state.PinnedFolders {
		if pf.ServerID == serverID {
			out = append(out, pf)
		}
	}
	return out
}

// PinFolder normalizes, deduplicates by serverID|path, and persists a pinned folder.
func (s *Store) PinFolder(pf model.PinnedFolder) ([]model.PinnedFolder, error) {
	pf.ServerID = strings.TrimSpace(pf.ServerID)
	pf.Path = model.CleanRemotePath(pf.Path)
	pf.Name = strings.TrimSpace(pf.Name)
	if pf.Name == "" {
		pf.Name = path.Base(pf.Path)
	}
	if pf.AddedAt == 0 {
		pf.AddedAt = time.Now().UnixMilli()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	prev := make([]model.PinnedFolder, len(s.state.PinnedFolders))
	copy(prev, s.state.PinnedFolders)

	updated := false
	for i := range s.state.PinnedFolders {
		if s.state.PinnedFolders[i].ServerID == pf.ServerID && model.CleanRemotePath(s.state.PinnedFolders[i].Path) == pf.Path {
			s.state.PinnedFolders[i] = pf
			updated = true
			break
		}
	}
	if !updated {
		s.state.PinnedFolders = append(s.state.PinnedFolders, pf)
	}

	if err := s.saveLocked(); err != nil {
		s.state.PinnedFolders = prev
		return nil, err
	}

	out := make([]model.PinnedFolder, len(s.state.PinnedFolders))
	copy(out, s.state.PinnedFolders)
	return out, nil
}

// UnpinFolder removes a pinned folder matching serverID and remotePath and persists the change.
func (s *Store) UnpinFolder(serverID, remotePath string) ([]model.PinnedFolder, error) {
	serverID = strings.TrimSpace(serverID)
	cleaned := model.CleanRemotePath(remotePath)

	s.mu.Lock()
	defer s.mu.Unlock()

	prev := make([]model.PinnedFolder, len(s.state.PinnedFolders))
	copy(prev, s.state.PinnedFolders)

	next := make([]model.PinnedFolder, 0, len(s.state.PinnedFolders))
	removed := false
	for _, pf := range s.state.PinnedFolders {
		if pf.ServerID == serverID && model.CleanRemotePath(pf.Path) == cleaned {
			removed = true
			continue
		}
		next = append(next, pf)
	}
	if removed {
		s.state.PinnedFolders = next
		if err := s.saveLocked(); err != nil {
			s.state.PinnedFolders = prev
			return nil, err
		}
	}

	out := make([]model.PinnedFolder, len(s.state.PinnedFolders))
	copy(out, s.state.PinnedFolders)
	return out, nil
}

// IsPinned reports whether remotePath on serverID is currently pinned.
func (s *Store) IsPinned(serverID, remotePath string) bool {
	serverID = strings.TrimSpace(serverID)
	cleaned := model.CleanRemotePath(remotePath)

	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, pf := range s.state.PinnedFolders {
		if pf.ServerID == serverID && model.CleanRemotePath(pf.Path) == cleaned {
			return true
		}
	}
	return false
}

// GetPrefs returns the current user preferences with missing defaults populated.
func (s *Store) GetPrefs() model.UserPrefs {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return normalizePrefDefaults(s.state.Prefs)
}

// SavePrefs updates and persists user preferences.
func (s *Store) SavePrefs(prefs model.UserPrefs) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	prev := s.state.Prefs
	s.state.Prefs = prefs

	if err := s.saveLocked(); err != nil {
		s.state.Prefs = prev
		return err
	}
	return nil
}

func (s *Store) saveLocked() error {
	data, err := json.MarshalIndent(s.state, "", "  ")
	if err != nil {
		return fmt.Errorf("store: marshal state: %w", err)
	}

	tmpFile, err := os.CreateTemp(s.dataDir, "state-*.tmp")
	if err != nil {
		return fmt.Errorf("store: create temp file: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(data); err != nil {
		return fmt.Errorf("store: write temp file: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		return fmt.Errorf("store: sync temp file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("store: close temp file: %w", err)
	}
	if err := os.Rename(tmpPath, s.filePath); err != nil {
		return fmt.Errorf("store: rename temp file: %w", err)
	}
	cleanup = false
	return nil
}

func (s *Store) generateUniqueServerIDLocked() string {
	for {
		var buf [6]byte
		if _, err := rand.Read(buf[:]); err != nil {
			id := fmt.Sprintf("srv-%d", time.Now().UnixNano())
			if !s.hasServerIDLocked(id) {
				return id
			}
			continue
		}
		id := "srv-" + hex.EncodeToString(buf[:])
		if !s.hasServerIDLocked(id) {
			return id
		}
	}
}

func (s *Store) hasServerIDLocked(id string) bool {
	for _, srv := range s.state.Servers {
		if srv.ID == id {
			return true
		}
	}
	return false
}

func progressKey(serverID, remotePath string) string {
	return serverID + "|" + remotePath
}

func normalizeBaseURL(raw string) string {
	u := strings.TrimSpace(raw)
	lower := strings.ToLower(u)
	switch {
	case strings.HasPrefix(lower, "webdavs://"):
		u = "https://" + u[len("webdavs://"):]
	case strings.HasPrefix(lower, "webdav://"):
		u = "http://" + u[len("webdav://"):]
	}
	return strings.TrimRight(u, "/")
}
