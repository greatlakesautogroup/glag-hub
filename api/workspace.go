package main

import (
	"encoding/json"
	"net/url"
	"strings"
)

type workspaceResult struct {
	ID, CustomerID, PrimaryEmail, OrgUnitPath string
	Archived                                  json.RawMessage
	Suspended                                 *bool
}

func (r workspaceResult) state() string {
	if r.Suspended == nil {
		return ""
	}
	switch string(r.Archived) {
	case "true":
		return "archived"
	case "", "false":
		if *r.Suspended {
			return "suspended"
		}
		return "active"
	default:
		return ""
	}
}

type googleRecord struct {
	DisplayName string
	Email       string
	State       string
	Aliases     []string
	OrgUnitPath string
}

func (s directorySources) workspaceReader() directoryReader[googleRecord] {
	usersURL := func(cursor string) string {
		query := url.Values{
			"customer":   {s.googleCustomerID},
			"maxResults": {"500"},
			"fields":     {"nextPageToken,users(id,customerId,primaryEmail,name/fullName,aliases,nonEditableAliases,suspended,archived,orgUnitPath)"},
		}
		if cursor != "" {
			query.Set("pageToken", cursor)
		}
		return workspaceUsers + "?" + query.Encode()
	}
	return directoryReader[googleRecord]{
		provider: googleFailure,
		tokens:   s.workspace.TokenSource,
		firstURL: usersURL(""),
		page: func(data []byte) (json.RawMessage, string, error) {
			var page struct {
				Users         json.RawMessage
				NextPageToken json.RawMessage
			}
			if json.Unmarshal(data, &page) != nil {
				return nil, "", invalidDirectoryData
			}
			if page.NextPageToken == nil {
				return page.Users, "", nil
			}
			cursor := readString(page.NextPageToken)
			if !directoryText(cursor) {
				return nil, "", invalidDirectoryData
			}
			return page.Users, usersURL(cursor), nil
		},
		row: s.readGoogleRecord,
	}
}

func (s directorySources) readGoogleRecord(raw json.RawMessage) (string, googleRecord, error) {
	var row struct {
		workspaceResult
		Name                        struct{ FullName string }
		Aliases, NonEditableAliases []string
	}
	if json.Unmarshal(raw, &row) != nil || !directoryText(row.ID) || row.CustomerID != s.googleCustomerID ||
		row.OrgUnitPath != "" && (!strings.HasPrefix(row.OrgUnitPath, "/") || strings.ContainsRune(row.OrgUnitPath, 0)) ||
		!directoryText(row.PrimaryEmail) || row.state() == "" || strings.ContainsRune(row.Name.FullName, 0) {
		return "", googleRecord{}, invalidDirectoryData
	}
	count := len(row.Aliases) + len(row.NonEditableAliases)
	if count > maxAccountAliases {
		return "", googleRecord{}, directoryLimit
	}
	aliases := append(make([]string, 0, count), row.Aliases...)
	aliases = append(aliases, row.NonEditableAliases...)
	for _, alias := range aliases {
		if !directoryText(alias) {
			return "", googleRecord{}, invalidDirectoryData
		}
	}
	name := directoryName(row.Name.FullName, row.PrimaryEmail)
	return row.ID, googleRecord{name, row.PrimaryEmail, row.state(), aliases, row.OrgUnitPath}, nil
}
