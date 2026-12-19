package dingtalk

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/Tencent/WeKnora/internal/aftersales/roster"
	"github.com/Tencent/WeKnora/internal/im"
)

// DirectoryClient uses the same application credential as the bound Stream
// worker. It only calls read APIs and never exposes an access token or response
// body to the administration server.
type DirectoryClient struct {
	token          func(context.Context) (string, error)
	client         *http.Client
	legacy, modern string
}

func NewDirectoryClient(clientID, clientSecret string) *DirectoryClient {
	a := &Adapter{clientID: clientID, clientSecret: clientSecret}
	return &DirectoryClient{token: a.getAccessToken, client: httpClient, legacy: "https://oapi.dingtalk.com", modern: apiBaseURL}
}

func (c *DirectoryClient) request(ctx context.Context, method, endpoint, token string, input any, result any) error {
	var raw []byte
	if input != nil {
		var err error
		raw, err = json.Marshal(input)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("x-acs-dingtalk-access-token", token)
	}
	response, err := c.client.Do(req)
	if err != nil {
		return roster.DirectoryError("unavailable")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		var fault struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		_ = im.DecodeIMResponse(response.Body, &fault)
		switch fault.Code {
		case "groupPermissionDenied", "groupTemplatePermissionDenied", "coolAppUninstalled", "coolAppUnexist", "coolAppPermissionDenied":
			return roster.DirectoryError("group_unsupported")
		case "auth.error":
			// DingTalk may report group-template and cool-app authorization
			// failures under its generic auth.error code, even when the
			// application's chat permission has already been granted.
			if strings.Contains(fault.Message, "coolAppCode") || strings.Contains(fault.Message, "群模板权限校验不通过") {
				return roster.DirectoryError("group_unsupported")
			}
		}
		if response.StatusCode == http.StatusForbidden || response.StatusCode == http.StatusUnauthorized || strings.Contains(strings.ToLower(fault.Code), "accessdenied") || fault.Code == "auth.error" {
			return roster.DirectoryError("permission_denied")
		}
		return roster.DirectoryError("unavailable")
	}
	if err := im.DecodeIMResponse(response.Body, result); err != nil {
		return roster.DirectoryError("unavailable")
	}
	return nil
}

func (c *DirectoryClient) old(ctx context.Context, token, path string, input any, result any) error {
	endpoint := c.legacy + path + "?" + url.Values{"access_token": {token}}.Encode()
	method := http.MethodPost
	if input == nil {
		method = http.MethodGet
	}
	var response struct {
		Errcode int64           `json:"errcode"`
		SubCode json.RawMessage `json:"sub_code"`
		Result  json.RawMessage `json:"result"`
	}
	if err := c.request(ctx, method, endpoint, "", input, &response); err != nil {
		return err
	}
	if response.Errcode != 0 {
		code := response.Errcode
		if code == 88 {
			code, _ = strconv.ParseInt(strings.Trim(string(response.SubCode), `"`), 10, 64)
		}
		switch code {
		case 50004, 60011, 60020, 60021:
			return roster.DirectoryError("permission_denied")
		default:
			return roster.DirectoryError("unavailable")
		}
	}
	if err := json.Unmarshal(response.Result, result); err != nil {
		return roster.DirectoryError("unavailable")
	}
	return nil
}

type directoryDepartment struct {
	ID   int64  `json:"dept_id"`
	Name string `json:"name"`
}

type directoryEmployee struct {
	ID    string `json:"userid"`
	Name  string `json:"name"`
	Title string `json:"title"`
}

func (c *DirectoryClient) ReadOrganization(ctx context.Context) (roster.OrganizationDirectory, error) {
	result := roster.OrganizationDirectory{People: []roster.DirectoryPerson{}}
	token, err := c.token(ctx)
	if err != nil {
		return result, roster.DirectoryError("unavailable")
	}
	var scope struct {
		Errcode int64 `json:"errcode"`
		Org     struct {
			Departments []int64  `json:"authed_dept"`
			Users       []string `json:"authed_user"`
		} `json:"auth_org_scopes"`
	}
	endpoint := c.legacy + "/auth/scopes?" + url.Values{"access_token": {token}}.Encode()
	if err = c.request(ctx, http.MethodGet, endpoint, "", nil, &scope); err != nil {
		return result, err
	}
	if scope.Errcode != 0 {
		return result, roster.DirectoryError("permission_denied")
	}
	if len(scope.Org.Departments) == 0 && len(scope.Org.Users) == 0 {
		return result, roster.DirectoryError("scope_unavailable")
	}
	result.FullScope = slices.Contains(scope.Org.Departments, int64(1))
	people := map[string]roster.DirectoryPerson{}
	add := func(employee directoryEmployee, department string) {
		if employee.ID == "" {
			return
		}
		person := people[employee.ID]
		person.StaffID = employee.ID
		if employee.Name != "" {
			person.Name = employee.Name
		}
		if employee.Title != "" {
			person.Title = employee.Title
		}
		if department != "" && !slices.Contains(person.Departments, department) {
			person.Departments = append(person.Departments, department)
		}
		people[employee.ID] = person
	}
	var queue []directoryDepartment
	for _, id := range scope.Org.Departments {
		if id <= 0 {
			continue
		}
		dept := directoryDepartment{ID: id, Name: "企业通讯录"}
		if id != 1 {
			if err := c.old(ctx, token, "/topapi/v2/department/get", map[string]any{"dept_id": id, "language": "zh_CN"}, &dept); err != nil {
				return result, err
			}
		}
		queue = append(queue, dept)
	}
	visited := map[int64]bool{}
	for len(queue) > 0 {
		dept := queue[0]
		queue = queue[1:]
		if dept.ID <= 0 || visited[dept.ID] {
			continue
		}
		visited[dept.ID] = true
		var children []directoryDepartment
		if err := c.old(ctx, token, "/topapi/v2/department/listsub", map[string]any{"dept_id": dept.ID, "language": "zh_CN"}, &children); err != nil {
			return result, err
		}
		for _, child := range children {
			if child.ID <= 0 {
				continue
			}
			if dept.ID != 1 {
				child.Name = dept.Name + " / " + child.Name
			}
			queue = append(queue, child)
		}
		for cursor := int64(0); ; {
			var page struct {
				List       []directoryEmployee `json:"list"`
				HasMore    bool                `json:"has_more"`
				NextCursor int64               `json:"next_cursor"`
			}
			if err := c.old(ctx, token, "/topapi/v2/user/list", map[string]any{"dept_id": dept.ID, "cursor": cursor, "size": 100, "language": "zh_CN"}, &page); err != nil {
				return result, err
			}
			for _, person := range page.List {
				add(person, dept.Name)
			}
			if !page.HasMore {
				break
			}
			if page.NextCursor <= cursor {
				return result, roster.DirectoryError("unavailable")
			}
			cursor = page.NextCursor
		}
	}
	for _, id := range scope.Org.Users {
		if _, ok := people[id]; ok {
			continue
		}
		var person directoryEmployee
		if err := c.old(ctx, token, "/topapi/v2/user/get", map[string]any{"userid": id, "language": "zh_CN"}, &person); err != nil {
			return result, err
		}
		add(person, "")
	}
	for _, person := range people {
		if person.Departments == nil {
			person.Departments = []string{}
		}
		slices.Sort(person.Departments)
		result.People = append(result.People, person)
	}
	return result, nil
}

func (c *DirectoryClient) ReadGroup(ctx context.Context, chatID string) ([]string, error) {
	token, err := c.token(ctx)
	if err != nil {
		return nil, roster.DirectoryError("unavailable")
	}
	members := []string{}
	seen := map[string]bool{}
	for next := ""; ; {
		var page struct {
			Success   bool     `json:"success"`
			MemberIDs []string `json:"memberUserIds"`
			HasMore   bool     `json:"hasMore"`
			NextToken string   `json:"nextToken"`
		}
		body := map[string]any{"openConversationId": chatID, "maxResults": 200}
		if next != "" {
			body["nextToken"] = next
		}
		if err := c.request(ctx, http.MethodPost, c.modern+"/v1.0/im/sceneGroups/members/batchQuery", token, body, &page); err != nil {
			return nil, err
		}
		if !page.Success {
			return nil, roster.DirectoryError("unavailable")
		}
		members = append(members, page.MemberIDs...)
		if !page.HasMore {
			return members, nil
		}
		if page.NextToken == "" || seen[page.NextToken] {
			return nil, roster.DirectoryError("unavailable")
		}
		seen[page.NextToken] = true
		next = page.NextToken
	}
}
