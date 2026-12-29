package model

import (
	"path"
	"strings"
	"unicode"
)

// LocalServerID is the reserved source ID for browsing and reading local filesystem comics.
const LocalServerID = "local"

type ServerConfig struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	BaseURL  string `json:"baseUrl"`  // e.g. "http://192.168.1.100:5244"
	RootPath string `json:"rootPath"` // e.g. "/dav" or "/dav/ssd"
	Username string `json:"username"`
	Password string `json:"password"`
}

type EntryKind string

const (
	KindDir     EntryKind = "dir"
	KindImage   EntryKind = "image"
	KindArchive EntryKind = "archive" // .zip, .cbz, .rar, .cbr, .7z, .cb7
	KindPDF     EntryKind = "pdf"
	KindOther   EntryKind = "other"
)

type Entry struct {
	Name        string    `json:"name"`
	Path        string    `json:"path"`
	Kind        EntryKind `json:"kind"`
	Size        int64     `json:"size"`
	ModTime     int64     `json:"modTime"`
	HasProgress bool      `json:"hasProgress"`
	LastPage    int       `json:"lastPage"`
	TotalPages  int       `json:"totalPages"`
}

type ListDirResponse struct {
	ServerID   string  `json:"serverId"`
	Path       string  `json:"path"`
	Parent     string  `json:"parent"`
	Entries    []Entry `json:"entries"`
	DurationMs int64   `json:"durationMs"`
}

type PageInfo struct {
	Index  int    `json:"index"`
	Name   string `json:"name"`
	URL    string `json:"url"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Size   int64  `json:"size"`
	MIME   string `json:"mime"`
}

type BookResponse struct {
	ServerID    string     `json:"serverId"`
	BookPath    string     `json:"bookPath"`
	ParentPath  string     `json:"parentPath"`
	Title       string     `json:"title"`
	BookKind    EntryKind  `json:"bookKind"`
	Pages       []PageInfo `json:"pages"`
	PdfURL      string     `json:"pdfUrl"`
	TotalPages  int        `json:"totalPages"`
	ResumePage  int        `json:"resumePage"`
	PrevChapter string     `json:"prevChapter"`
	NextChapter string     `json:"nextChapter"`
	PrevTitle   string     `json:"prevTitle"`
	NextTitle   string     `json:"nextTitle"`
	DurationMs  int64      `json:"durationMs"`
}

type ProgressRecord struct {
	ServerID   string    `json:"serverId"`
	BookPath   string    `json:"bookPath"`
	ParentPath string    `json:"parentPath"`
	Title      string    `json:"title"`
	BookKind   EntryKind `json:"bookKind"`
	Page       int       `json:"page"`
	TotalPages int       `json:"totalPages"`
	UpdatedAt  int64     `json:"updatedAt"`
}

type ParentProgress struct {
	ServerID     string `json:"serverId"`
	ParentPath   string `json:"parentPath"`
	LastBookPath string `json:"lastBookPath"`
	LastTitle    string `json:"lastTitle"`
	LastPage     int    `json:"lastPage"`
	TotalPages   int    `json:"totalPages"`
	UpdatedAt    int64  `json:"updatedAt"`
}

type PinnedFolder struct {
	ServerID string `json:"serverId"`
	Path     string `json:"path"`
	Name     string `json:"name"`
	AddedAt  int64  `json:"addedAt"`
}

type UserPrefs struct {
	ThemeMode      string `json:"themeMode"`      // "system" | "light" | "dark"
	ViewMode       string `json:"viewMode"`       // "single" | "double" | "scroll"
	MangaRTL       bool   `json:"mangaRtl"`       // right-to-left
	FitMode        string `json:"fitMode"`        // "contain" | "width" | "height" | "original"
	SortBy         string `json:"sortBy"`         // "name" | "mtime" | "size" | "kind"
	SortDesc       bool   `json:"sortDesc"`
	SidebarPinned  bool   `json:"sidebarPinned"`
	SliderPinned   bool   `json:"sliderPinned"`
	ActiveServerID string `json:"activeServerId"`
	LastLocalDir   string `json:"lastLocalDir,omitempty"`
}

type AppBootstrap struct {
	Servers   []ServerConfig   `json:"servers"`
	Pinned    []PinnedFolder   `json:"pinned"`
	Prefs     UserPrefs        `json:"prefs"`
	History   []ProgressRecord `json:"history"`
	MediaBase string           `json:"mediaBase"`
}

func DefaultPrefs() UserPrefs {
	return UserPrefs{
		ThemeMode:     "system",
		ViewMode:      "single",
		MangaRTL:      false,
		FitMode:       "contain",
		SortBy:        "name",
		SortDesc:      false,
		SidebarPinned: true,
		SliderPinned:  true,
	}
}

func CleanRemotePath(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	cleaned := path.Clean(p)
	if cleaned == "." {
		return "/"
	}
	return cleaned
}

func ParentRemotePath(p string) string {
	cleaned := CleanRemotePath(p)
	if cleaned == "/" {
		return ""
	}
	parent := path.Dir(cleaned)
	if parent == cleaned {
		return ""
	}
	return parent
}

func ClassifyFile(name string, isDir bool) EntryKind {
	if isDir {
		return KindDir
	}
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".jpg", ".jpeg", ".jfif", ".png", ".gif", ".webp", ".avif", ".bmp", ".heic", ".heif", ".jxl", ".tif", ".tiff", ".svg":
		return KindImage
	case ".zip", ".cbz", ".rar", ".cbr", ".7z", ".cb7":
		return KindArchive
	case ".pdf":
		return KindPDF
	default:
		return KindOther
	}
}

func MimeByFilename(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".jpg", ".jpeg", ".jfif":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".avif":
		return "image/avif"
	case ".bmp":
		return "image/bmp"
	case ".svg":
		return "image/svg+xml"
	case ".heic":
		return "image/heic"
	case ".heif":
		return "image/heif"
	case ".jxl":
		return "image/jxl"
	case ".pdf":
		return "application/pdf"
	default:
		return "application/octet-stream"
	}
}

func IsIgnoredName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return true
	}
	lower := strings.ToLower(name)
	if strings.HasPrefix(name, "._") || lower == ".ds_store" || lower == "thumbs.db" || lower == "desktop.ini" || lower == "__macosx" {
		return true
	}
	if lower == "$recycle.bin" || lower == "system volume information" || lower == "recycler" {
		return true
	}
	return false
}

// NaturalLess compares strings in human/natural numeric order (a2 < a10, ch01 < ch2).
func NaturalLess(a, b string) bool {
	ra := []rune(strings.ToLower(a))
	rb := []rune(strings.ToLower(b))
	ia, ib := 0, 0

	for ia < len(ra) && ib < len(rb) {
		da := unicode.IsDigit(ra[ia])
		db := unicode.IsDigit(rb[ib])

		if da && db {
			// Skip leading zeros while tracking original slice length for tie-break
			sa, sb := ia, ib
			for ia < len(ra) && unicode.IsDigit(ra[ia]) {
				ia++
			}
			for ib < len(rb) && unicode.IsDigit(rb[ib]) {
				ib++
			}
			na := trimLeadingZeros(ra[sa:ia])
			nb := trimLeadingZeros(rb[sb:ib])
			if len(na) != len(nb) {
				return len(na) < len(nb)
			}
			for k := 0; k < len(na); k++ {
				if na[k] != nb[k] {
					return na[k] < nb[k]
				}
			}
			// Equal numeric value: shorter original zero-padding sorts first
			if (ia - sa) != (ib - sb) {
				return (ia - sa) < (ib - sb)
			}
			continue
		}

		if ra[ia] != rb[ib] {
			return ra[ia] < rb[ib]
		}
		ia++
		ib++
	}

	return len(ra) < len(rb)
}

func trimLeadingZeros(r []rune) []rune {
	i := 0
	for i < len(r)-1 && r[i] == '0' {
		i++
	}
	return r[i:]
}
