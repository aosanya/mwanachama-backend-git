package mwanachamagit

const (
	CompareModeFiles   = "files"
	CompareModePatch   = "patch"
	CompareBaseMerge   = "merge-base"
	CompareBaseTips    = "tips"
	compareLimitNormal = 50
	compareLimitMost   = 500
)

type CompareRequest struct {
	Repo   string `json:"repo,omitempty" query:"repo"`
	From   string `json:"from" query:"from"`
	To     string `json:"to" query:"to"`
	Mode   string `json:"mode,omitempty" query:"mode"`
	Path   string `json:"path,omitempty" query:"path"`
	Base   string `json:"base,omitempty" query:"base"`
	Limit  int    `json:"limit,omitempty" query:"limit,min=0"`
	Offset int    `json:"offset,omitempty" query:"offset,min=0"`
}

type ChangedFile struct {
	Path      string `json:"path"`
	Operation string `json:"operation"`
	Added     int    `json:"added"`
	Removed   int    `json:"removed"`
	Binary    bool   `json:"binary,omitempty"`
	Patch     string `json:"patch,omitempty"`
}

type Comparison struct {
	From  string        `json:"from"`
	To    string        `json:"to"`
	Base  string        `json:"base,omitempty"`
	Total int           `json:"total"`
	Items []ChangedFile `json:"items"`
}
