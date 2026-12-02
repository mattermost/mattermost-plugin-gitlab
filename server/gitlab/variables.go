// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package gitlab

import (
	"context"

	"github.com/pkg/errors"
	internGitlab "github.com/xanzy/go-gitlab"
	"golang.org/x/oauth2"
)

// CIVariable is one GitLab CI/CD variable. Masked values must be a single
// line of letters, digits, and a small set of symbols. A URL is left unmasked.
type CIVariable struct {
	Key         string
	Value       string
	Description string
	Masked      bool
	Protected   bool
}

type ciVariableAPI func() (*internGitlab.Response, error)

func (g *gitlab) UpsertGroupCIVariable(ctx context.Context, _ *UserInfo, token *oauth2.Token, group string, variable CIVariable) error {
	client, err := g.GitlabConnect(*token)
	if err != nil {
		return err
	}
	return upsertCIVariable(
		func() (*internGitlab.Response, error) {
			_, resp, err := client.GroupVariables.GetVariable(group, variable.Key, internGitlab.WithContext(ctx))
			return resp, err
		},
		func() (*internGitlab.Response, error) {
			_, resp, err := client.GroupVariables.CreateVariable(group, groupVariableCreate(variable), internGitlab.WithContext(ctx))
			return resp, err
		},
		func() (*internGitlab.Response, error) {
			_, resp, err := client.GroupVariables.UpdateVariable(group, variable.Key, groupVariableUpdate(variable), internGitlab.WithContext(ctx))
			return resp, err
		},
	)
}

func (g *gitlab) UpsertProjectCIVariable(ctx context.Context, _ *UserInfo, token *oauth2.Token, project string, variable CIVariable) error {
	client, err := g.GitlabConnect(*token)
	if err != nil {
		return err
	}
	return upsertCIVariable(
		func() (*internGitlab.Response, error) {
			_, resp, err := client.ProjectVariables.GetVariable(project, variable.Key, nil, internGitlab.WithContext(ctx))
			return resp, err
		},
		func() (*internGitlab.Response, error) {
			_, resp, err := client.ProjectVariables.CreateVariable(project, projectVariableCreate(variable), internGitlab.WithContext(ctx))
			return resp, err
		},
		func() (*internGitlab.Response, error) {
			_, resp, err := client.ProjectVariables.UpdateVariable(project, variable.Key, projectVariableUpdate(variable), internGitlab.WithContext(ctx))
			return resp, err
		},
	)
}

// upsertCIVariable updates a variable that already exists. A missing key is created.
// Running webhook add again refreshes the URL and the protected flag without a second token.
func upsertCIVariable(get, create, update ciVariableAPI) error {
	resp, err := get()
	if err != nil {
		if errors.Is(checkResponse(resp), ErrNotFound) {
			resp, err = create()
			return finishCIVariableWrite(resp, err)
		}
		return finishCIVariableWrite(resp, err)
	}
	resp, err = update()
	return finishCIVariableWrite(resp, err)
}

func finishCIVariableWrite(resp *internGitlab.Response, err error) error {
	if respErr := checkResponse(resp); respErr != nil {
		return respErr
	}
	return err
}

func groupVariableCreate(variable CIVariable) *internGitlab.CreateGroupVariableOptions {
	env := "*"
	variableType := internGitlab.EnvVariableType
	return &internGitlab.CreateGroupVariableOptions{
		Key:              &variable.Key,
		Value:            &variable.Value,
		Description:      &variable.Description,
		EnvironmentScope: &env,
		Masked:           &variable.Masked,
		Protected:        &variable.Protected,
		Raw:              boolPtr(true),
		VariableType:     &variableType,
	}
}

func groupVariableUpdate(variable CIVariable) *internGitlab.UpdateGroupVariableOptions {
	env := "*"
	variableType := internGitlab.EnvVariableType
	return &internGitlab.UpdateGroupVariableOptions{
		Value:            &variable.Value,
		Description:      &variable.Description,
		EnvironmentScope: &env,
		Masked:           &variable.Masked,
		Protected:        &variable.Protected,
		Raw:              boolPtr(true),
		VariableType:     &variableType,
	}
}

func projectVariableCreate(variable CIVariable) *internGitlab.CreateProjectVariableOptions {
	env := "*"
	variableType := internGitlab.EnvVariableType
	return &internGitlab.CreateProjectVariableOptions{
		Key:              &variable.Key,
		Value:            &variable.Value,
		Description:      &variable.Description,
		EnvironmentScope: &env,
		Masked:           &variable.Masked,
		Protected:        &variable.Protected,
		Raw:              boolPtr(true),
		VariableType:     &variableType,
	}
}

func projectVariableUpdate(variable CIVariable) *internGitlab.UpdateProjectVariableOptions {
	env := "*"
	variableType := internGitlab.EnvVariableType
	return &internGitlab.UpdateProjectVariableOptions{
		Value:            &variable.Value,
		Description:      &variable.Description,
		EnvironmentScope: &env,
		Masked:           &variable.Masked,
		Protected:        &variable.Protected,
		Raw:              boolPtr(true),
		VariableType:     &variableType,
	}
}

func boolPtr(v bool) *bool {
	return &v
}
