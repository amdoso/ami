package protocol

// ProtocolVersion is the current Amdoso Ingestion Protocol version.
const ProtocolVersion = "2.0"

// IngestPayload is the language-agnostic AST ingestion request body (Amdoso Protocol v2).
type IngestPayload struct {
	ProtocolVersion string         `json:"protocolVersion"`
	Mode            string         `json:"mode"` // DIFF or FULL
	ProjectCode     string         `json:"projectCode"`
	ConflictPolicy  string         `json:"conflictPolicy,omitempty"` // SAFE_MERGE (default) or REJECT
	Service         ServiceInfo    `json:"service"`
	Target          TargetInfo     `json:"target"`
	Git             GitInfo        `json:"git"`
	Endpoints       []EndpointSpec `json:"endpoints"`
}

type ServiceInfo struct {
	ServiceKey string      `json:"serviceKey"`
	Name       string      `json:"name"`
	Language   string      `json:"language"`
	Framework  string      `json:"framework"`
	RepoURL    string      `json:"repoUrl,omitempty"`
	Scanner    ScannerInfo `json:"scanner"`
}

type ScannerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type TargetInfo struct {
	ReleaseVersion string `json:"releaseVersion,omitempty"`
	TaskKey        string `json:"taskKey,omitempty"`
	EnvKey         string `json:"envKey,omitempty"`
	BaseURL        string `json:"baseUrl,omitempty"`
}

type GitInfo struct {
	Branch       string   `json:"branch,omitempty"`
	Commit       string   `json:"commit,omitempty"`
	BaseCommit   string   `json:"baseCommit,omitempty"`
	Author       string   `json:"author,omitempty"`
	ChangedFiles []string `json:"changedFiles,omitempty"`
}

type EndpointSpec struct {
	Action      string                  `json:"action"` // UPSERT or DELETE
	Method      string                  `json:"method"`
	Path        string                  `json:"path"`
	OperationID string                  `json:"operationId,omitempty"`
	Summary     string                  `json:"summary,omitempty"`
	Description string                  `json:"description,omitempty"`
	Tags        []string                `json:"tags,omitempty"`
	Deprecated  bool                    `json:"deprecated,omitempty"`
	Auth        AuthSpec                `json:"auth"`
	Request     RequestSpec             `json:"request"`
	Responses   map[string]ResponseSpec `json:"responses"`
	Source      SourceLocation          `json:"source"`
	Extensions  map[string]any          `json:"extensions,omitempty"`
}

type AuthSpec struct {
	Required bool     `json:"required"`
	Schemes  []string `json:"schemes,omitempty"`
	Encrypt  bool     `json:"encrypt,omitempty"`
}

type RequestSpec struct {
	Headers     map[string]any `json:"headers,omitempty"`
	PathParams  map[string]any `json:"pathParams,omitempty"`
	QueryParams map[string]any `json:"queryParams,omitempty"`
	Body        *BodySpec      `json:"body,omitempty"`
}

type BodySpec struct {
	ContentType string         `json:"contentType"`
	Schema      map[string]any `json:"schema"`
}

type ResponseSpec struct {
	Description string         `json:"description,omitempty"`
	ContentType string         `json:"contentType,omitempty"`
	Schema      map[string]any `json:"schema,omitempty"`
}

type SourceLocation struct {
	File string `json:"file,omitempty"`
	Line int    `json:"line,omitempty"`
}

// IngestResponse is returned by /api/v2/ingest/preview and /api/v2/ingest/push.
type IngestResponse struct {
	ReleaseVersion string         `json:"releaseVersion"`
	TaskKey        string         `json:"taskKey,omitempty"`
	Preview        bool           `json:"preview,omitempty"`
	Summary        IngestSummary  `json:"summary"`
	Changes        []ChangeDetail `json:"changes"`
}

type IngestSummary struct {
	Created   int `json:"created"`
	Updated   int `json:"updated"`
	Deleted   int `json:"deleted"`
	Unchanged int `json:"unchanged"`
}

type ChangeDetail struct {
	Method      string   `json:"method"`
	Path        string   `json:"path"`
	ChangeType  string   `json:"changeType"` // CREATED / UPDATED / DELETED / UNCHANGED
	Breaking    bool     `json:"breaking"`
	BreakReason []string `json:"breakReason,omitempty"`
	PortalURL   string   `json:"portalUrl,omitempty"`
}
