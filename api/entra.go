package main

import (
	"encoding/json"
	"net/url"
	"strings"
)

const (
	graphHost      = "graph.microsoft.com"
	graphUsersPath = "/v1.0/users"
)

type entraRecord struct {
	DisplayName    string
	UPN            string
	UserType       string
	State          string
	Email          *string
	Aliases        []string
	OfficeLocation string
}

func (s directorySources) entraReader() directoryReader[entraRecord] {
	query := url.Values{
		"$top":    {"999"},
		"$select": {"id,displayName,mail,userPrincipalName,proxyAddresses,userType,accountEnabled,officeLocation"},
	}
	return directoryReader[entraRecord]{
		provider: entraFailure,
		tokens:   s.entra.TokenSource,
		firstURL: graphUsers + "?" + query.Encode(),
		page: func(data []byte) (json.RawMessage, string, error) {
			var page struct {
				Value json.RawMessage
				Next  json.RawMessage `json:"@odata.nextLink"`
			}
			if json.Unmarshal(data, &page) != nil {
				return nil, "", invalidDirectoryData
			}
			if page.Next == nil {
				return page.Value, "", nil
			}
			next := readString(page.Next)
			link, err := url.Parse(next)
			if err != nil || link.Scheme != "https" || link.User != nil || strings.Contains(next, "#") ||
				!strings.EqualFold(link.Host, graphHost) && !strings.EqualFold(link.Host, graphHost+":443") ||
				link.EscapedPath() != graphUsersPath {
				return nil, "", invalidDirectoryData
			}
			return page.Value, next, nil
		},
		row: readEntraRecord,
	}
}

func readEntraRecord(raw json.RawMessage) (string, entraRecord, error) {
	var row struct {
		ID, DisplayName, UserPrincipalName, OfficeLocation string
		Mail, UserType                                     *string
		ProxyAddresses                                     []string
		AccountEnabled                                     *bool
	}
	if json.Unmarshal(raw, &row) != nil {
		return "", entraRecord{}, invalidDirectoryData
	}
	id := canonicalUUID(row.ID)
	if id == "" || strings.ContainsRune(row.OfficeLocation, 0) ||
		!directoryText(row.UserPrincipalName) || row.AccountEnabled == nil || strings.ContainsRune(row.DisplayName, 0) {
		return "", entraRecord{}, invalidDirectoryData
	}
	userType := "unknown"
	if row.UserType != nil {
		if *row.UserType != "Member" && *row.UserType != "Guest" {
			return "", entraRecord{}, invalidDirectoryData
		}
		userType = *row.UserType
	}
	state := "disabled"
	if *row.AccountEnabled {
		state = "active"
	}
	aliases := []string{}
	for _, address := range row.ProxyAddresses {
		if !directoryText(address) {
			return "", entraRecord{}, invalidDirectoryData
		}
		prefix, alias, _ := strings.Cut(address, ":")
		if !strings.EqualFold(prefix, "smtp") {
			continue
		}
		if !directoryText(alias) {
			return "", entraRecord{}, invalidDirectoryData
		}
		aliases = append(aliases, alias)
		if len(aliases) > maxAccountAliases {
			return "", entraRecord{}, directoryLimit
		}
	}
	var email *string
	fallback := row.UserPrincipalName
	if row.Mail != nil && strings.TrimSpace(*row.Mail) != "" {
		if strings.ContainsRune(*row.Mail, 0) {
			return "", entraRecord{}, invalidDirectoryData
		}
		email, fallback = row.Mail, *row.Mail
	}
	name := directoryName(row.DisplayName, fallback)
	return id, entraRecord{name, row.UserPrincipalName, userType, state, email, aliases, strings.TrimSpace(row.OfficeLocation)}, nil
}
