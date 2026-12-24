package domain

// Entity is a record of the flat entity list: PPFA, CX or Personal are
// all ordinary records.
type Entity struct {
	ID string `json:"id"`
	// OrgKey is the stable slug used in org links, kept across renames.
	OrgKey string `json:"orgKey"`
	Name   string `json:"name"`
	Color  string `json:"color"`
	// IconAddress is where the icon image is served, empty without one.
	IconAddress string `json:"iconAddress"`
	IconID      string `json:"iconId"`
	IsDefault   bool   `json:"isDefault"`
	Archived    bool   `json:"archived"`
	Revision    int    `json:"revision"`
	// UsageCount is the number of projects of the entity.
	UsageCount int `json:"usageCount"`
	// ParentID is the entity this one belongs to, empty at the top.
	ParentID string `json:"parentId"`
}

// Tag is a record of the shared tag list.
type Tag struct {
	ID string `json:"id"`
	// Key is the normalized form stored in sidecars.
	Key      string `json:"key"`
	Label    string `json:"label"`
	Color    string `json:"color"`
	Revision int    `json:"revision"`
	// UsageCount is the number of projects that carry the tag.
	UsageCount int `json:"usageCount"`
}

// Project statuses.
const (
	StatusPotential = "potential"
	StatusActive    = "active"
	StatusOnHold    = "on-hold"
	StatusDone      = "done"
	StatusArchived  = "archived"
)

// DefaultProjectColor is the teal a project uses when neither it nor its
// entity sets a colour.
const DefaultProjectColor = "#087565"

// Project is an enrolled project with the values of its root sidecar.
type Project struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	// RootPath is the dossier path of the project folder, empty when the
	// project is detached.
	RootPath string  `json:"rootPath"`
	Entity   *Entity `json:"entity"`
	Personal bool    `json:"personal"`
	Status   string  `json:"status"`
	Priority string  `json:"priority"`
	// Color is the colour shown: the project override, else the entity
	// colour, else teal.
	Color string `json:"color"`
	// ExplicitColor is the project override alone, empty when inherited.
	ExplicitColor string         `json:"explicitColor"`
	IconID        string         `json:"iconId"`
	IconAddress   string         `json:"iconAddress"`
	Initial       string         `json:"initial"`
	Ticket        string         `json:"ticket"`
	Repo          string         `json:"repo"`
	Confluence    string         `json:"confluence"`
	Tags          []Tag          `json:"tags"`
	Aliases       []string       `json:"aliases"`
	Custom        map[string]any `json:"custom"`
	Revision      int            `json:"revision"`
	// Detached tells the root folder went missing and awaits reconciliation.
	Detached bool `json:"detached"`
}

// ProjectContext tells which project a folder or file belongs to.
type ProjectContext struct {
	Project Project `json:"project"`
	// FolderPath is the folder the context was read from.
	FolderPath string `json:"folderPath"`
	// IsRoot tells the folder is the project folder itself.
	IsRoot bool `json:"isRoot"`
	// State is the state of the folder sidecar: current, pending, conflict,
	// invalid or missing.
	State string `json:"state"`
}

// MoveImpact tells what moving a folder does to project membership, so the
// move can be previewed and confirmed before inherited fields change.
type MoveImpact struct {
	SourceProject *Project `json:"sourceProject"`
	TargetProject *Project `json:"targetProject"`
	// Folders is the number of folders whose sidecar changes.
	Folders int `json:"folders"`
	// ReplacesInherited tells the branch takes the properties of another
	// project; RemovesInherited tells it leaves every project.
	ReplacesInherited bool `json:"replacesInherited"`
	RemovesInherited  bool `json:"removesInherited"`
	// MovesProject tells the moved folder is a project root, which keeps
	// its identifier.
	MovesProject bool `json:"movesProject"`
	// Blocked explains why the move is refused.
	Blocked string `json:"blocked"`
}
