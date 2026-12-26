package fssrunner

import "time"

type BuildInfo struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	Date    string `json:"date"`
	Channel string `json:"channel,omitempty"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
}

// Handshake is what the GUI reads first: the build plus the protocol version.
type Handshake struct {
	FormatVersion int `json:"formatVersion"`
	BuildInfo
}

// Supported reports whether the protocol version lies in [lo, hi].
func (h Handshake) Supported(lo, hi int) bool {
	return h.FormatVersion >= lo && h.FormatVersion <= hi
}

type VersionResult struct {
	Version          string  `json:"version"`
	Commit           string  `json:"commit"`
	Date             string  `json:"date"`
	Channel          string  `json:"channel,omitempty"`
	Latest           *string `json:"latest"`
	UpdateAvailable  bool    `json:"updateAvailable"`
	UpdateCheckError string  `json:"updateCheckError,omitempty"`
}

type CheckResult struct {
	URL               string       `json:"url"`
	Supported         bool         `json:"supported"`
	Scraper           string       `json:"scraper,omitempty"`
	Patterns          []string     `json:"patterns,omitempty"`
	RequestSupportURL string       `json:"requestSupportUrl,omitempty"`
	Retired           *RetiredSite `json:"retired,omitempty"`
}

type RetiredSite struct {
	Name   string `json:"name"`
	Date   string `json:"date"`
	Reason string `json:"reason"`
}

type Studio struct {
	URL           string     `json:"url"`
	SiteID        string     `json:"siteId"`
	Name          string     `json:"name,omitempty"`
	LastScrapedAt *time.Time `json:"lastScrapedAt"`
	// Interrupted: its last scrape was cut off; the next run repairs it.
	Interrupted bool `json:"interrupted,omitempty"`
}

// StudiosResult is the result of `list-studios`. The paging fields are set
// only when a paging flag was passed.
type StudiosResult struct {
	Count   int      `json:"count"`
	Total   *int     `json:"total,omitempty"`
	Offset  *int     `json:"offset,omitempty"`
	Limit   *int     `json:"limit,omitempty"`
	HasMore *bool    `json:"hasMore,omitempty"`
	Studios []Studio `json:"studios"`
}

type ScenesSource struct {
	Kind string `json:"kind"`
	Path string `json:"path"`
}

type ScenesResult struct {
	Source  ScenesSource `json:"source"`
	Total   int          `json:"total"`
	Offset  int          `json:"offset"`
	Limit   int          `json:"limit"`
	Count   int          `json:"count"`
	HasMore bool         `json:"hasMore"`
	Scenes  []Scene      `json:"scenes"`
}

// Scene mirrors the studio-file schema (docs/schema/studio-file.schema.json).
type Scene struct {
	ID              string            `json:"id"`
	SiteID          string            `json:"siteId"`
	StudioURL       string            `json:"studioUrl"`
	ExternalIDs     map[string]string `json:"externalIds,omitempty"`
	Title           string            `json:"title"`
	URL             string            `json:"url"`
	Date            *time.Time        `json:"date,omitempty"`
	Description     string            `json:"description,omitempty"`
	Thumbnail       string            `json:"thumbnail,omitempty"`
	Preview         string            `json:"preview,omitempty"`
	Performers      []string          `json:"performers,omitempty"`
	Director        string            `json:"director,omitempty"`
	Studio          string            `json:"studio,omitempty"`
	Tags            []string          `json:"tags,omitempty"`
	Categories      []string          `json:"categories,omitempty"`
	Series          string            `json:"series,omitempty"`
	SeriesPart      int               `json:"seriesPart,omitempty"`
	Duration        int               `json:"duration,omitempty"`
	Resolution      string            `json:"resolution,omitempty"`
	Width           int               `json:"width,omitempty"`
	Height          int               `json:"height,omitempty"`
	Format          string            `json:"format,omitempty"`
	Views           int               `json:"views,omitempty"`
	Likes           int               `json:"likes,omitempty"`
	Comments        int               `json:"comments,omitempty"`
	PriceHistory    []PriceSnapshot   `json:"priceHistory,omitempty"`
	LowestPrice     float64           `json:"lowestPrice,omitempty"`
	LowestPriceDate *time.Time        `json:"lowestPriceDate,omitempty"`
	FirstSeenAt     *time.Time        `json:"firstSeenAt,omitempty"`
	ScrapedAt       time.Time         `json:"scrapedAt"`
	DeletedAt       *time.Time        `json:"deletedAt,omitempty"`
	DetailMissing   bool              `json:"detailMissing,omitempty"`
}

type PriceSnapshot struct {
	Date            time.Time `json:"date"`
	Regular         float64   `json:"regular"`
	Discounted      float64   `json:"discounted,omitempty"`
	IsFree          bool      `json:"isFree"`
	IsOnSale        bool      `json:"isOnSale"`
	DiscountPercent int       `json:"discountPercent,omitempty"`
	Currency        string    `json:"currency,omitempty"`
}

type CreatorsResult struct {
	Dir      string    `json:"dir"`
	Count    int       `json:"count"`
	Creators []Creator `json:"creators"`
}

type Creator struct {
	Name    string         `json:"name"`
	Aliases []string       `json:"aliases"`
	File    string         `json:"file"`
	Stores  []CreatorStore `json:"stores"`
}

// CreatorStore is one storefront of a creator. Delay is in milliseconds.
type CreatorStore struct {
	URL           string     `json:"url"`
	Enabled       bool       `json:"enabled"`
	Delay         *int       `json:"delay,omitempty"`
	Language      string     `json:"language,omitempty"`
	Note          string     `json:"note,omitempty"`
	LastScrapedAt *time.Time `json:"lastScrapedAt,omitempty"`
}

type ConfigPathResult struct {
	Path     string   `json:"path"`
	Exists   bool     `json:"exists"`
	Searched []string `json:"searched"`
}

type DoctorResult struct {
	AllOK  bool          `json:"allOk"`
	Checks []DoctorCheck `json:"checks"`
}

type DoctorCheck struct {
	Section string `json:"section"`
	Name    string `json:"name"`
	OK      bool   `json:"ok"`
	// Status is "ok", "warn" or "fail"; OK stays true for a warning.
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
	// Acknowledged lists history flags covered by `fss doctor --ack`.
	Acknowledged []string `json:"acknowledged,omitempty"`
	// Notes are findings that do not fail the check.
	Notes []string `json:"notes,omitempty"`
	// Interrupted is set on the "interrupted scrapes" check, one entry per marked studio.
	Interrupted []DoctorInterrupted `json:"interrupted,omitempty"`
	// Duplicates is set on the "studios stored twice" check, one entry per group.
	Duplicates []DoctorDuplicate `json:"duplicates,omitempty"`
}

// DoctorDuplicate is one studio stored under several URLs. Reason is
// "identity" or "scenes"; Shared is the scene overlap for "scenes".
type DoctorDuplicate struct {
	Reason string   `json:"reason"`
	URLs   []string `json:"urls"`
	Shared int      `json:"shared,omitempty"`
}

// DoctorInterrupted is a studio whose last scrape was cut off.
type DoctorInterrupted struct {
	URL   string    `json:"url"`
	Since time.Time `json:"since"`
}
