package main

//go:generate node ../tools/generate-actions.mjs

type roleCode string

type roleOption struct {
	Code       roleCode    `json:"code"`
	Label      string      `json:"label"`
	Department string      `json:"department"`
	Scopes     []scopeKind `json:"scopes"`
	Actions    []action    `json:"actions"`
}

type rooftop struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type dealership struct {
	ID        string `json:"id"`
	RooftopID string `json:"rooftopId"`
	Name      string `json:"name"`
}

type scope struct {
	Kind scopeKind `json:"kind"`
	ID   string    `json:"id,omitempty"`
}

type grant struct {
	Role  roleCode `json:"role"`
	Scope scope    `json:"scope"`
}

func grantSet(grants []grant) map[grant]bool {
	index := make(map[grant]bool, len(grants))
	for _, g := range grants {
		index[g] = true
	}
	return index
}
