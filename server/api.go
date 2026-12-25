// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/gorilla/mux"
	"github.com/pkg/errors"
	"golang.org/x/oauth2"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/mattermost/mattermost/server/public/pluginapi/cluster"
	"github.com/mattermost/mattermost/server/public/pluginapi/experimental/bot/logger"
	"github.com/mattermost/mattermost/server/public/pluginapi/experimental/flow"
	internGitlab "github.com/xanzy/go-gitlab"

	"github.com/mattermost/mattermost-plugin-gitlab/server/gitlab"
	"github.com/mattermost/mattermost-plugin-gitlab/server/subscription"
)

var oauthStateRegexp = regexp.MustCompile(`^[a-z0-9]{15}_[a-z0-9]{26}$`)

const (
	APIErrorIDNotConnected = "not_connected"

	queryParamSearch    = "search"
	queryParamProjectID = "projectID"
	requestTimeout      = 30 * time.Second

	maxAPIRequestBodySize     = 1 << 20
	maxWebhookRequestBodySize = 25 << 20
	maxMCPRequestBodySize     = 25 << 20
)

func (p *Plugin) ServeHTTP(c *plugin.Context, w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	p.router.ServeHTTP(w, r)
}

func (p *Plugin) initializeAPI() {
	p.router = mux.NewRouter()
	p.router.Use(p.withRecovery)

	p.router.PathPrefix("/mcp").Handler(limitRequestBody(maxMCPRequestBodySize)(http.HandlerFunc(p.serveMCPHTTP)))

	oauthRouter := p.router.PathPrefix("/oauth").Subrouter()
	apiRouter := p.router.PathPrefix("/api/v1").Subrouter()
	apiRouter.Use(limitRequestBody(maxAPIRequestBodySize))
	apiRouter.Use(p.checkConfigured)

	p.router.HandleFunc("/webhook", p.handleWebhook).Methods(http.MethodPost)

	oauthRouter.HandleFunc("/connect", p.checkAuth(p.attachContext(p.connectUserToGitlab), ResponseTypePlain)).Methods(http.MethodGet)
	oauthRouter.HandleFunc("/complete", p.checkAuth(p.attachContext(p.completeConnectUserToGitlab), ResponseTypePlain)).Methods(http.MethodGet)

	apiRouter.HandleFunc("/connected", p.attachContext(p.getConnected)).Methods(http.MethodGet)

	apiRouter.HandleFunc("/autocomplete/webhook-add/events", p.checkAuth(p.autocompleteWebhookAddEvents, ResponseTypeJSON)).Methods(http.MethodGet)
	apiRouter.HandleFunc("/autocomplete/notify-add/all-branches", p.checkAuth(p.autocompleteNotifyAllBranches, ResponseTypeJSON)).Methods(http.MethodGet)

	apiRouter.HandleFunc("/user", p.checkAuth(p.attachContext(p.getGitlabUser), ResponseTypeJSON)).Methods(http.MethodPost)
	apiRouter.HandleFunc("/todo", p.checkAuth(p.attachUserContext(p.postToDo), ResponseTypeJSON)).Methods(http.MethodPost)
	apiRouter.HandleFunc("/issue", p.checkAuth(p.attachUserContext(p.createIssue), ResponseTypePlain)).Methods(http.MethodPost)
	apiRouter.HandleFunc("/subscription/message", p.checkAuth(p.attachUserContext(p.saveMessageTemplate), ResponseTypeJSON)).Methods(http.MethodPost)
	apiRouter.HandleFunc("/attachcommenttoissue", p.checkAuth(p.attachUserContext(p.attachCommentToIssue), ResponseTypePlain)).Methods(http.MethodPost)
	apiRouter.HandleFunc("/projects", p.checkAuth(p.attachUserContext(p.getYourProjects), ResponseTypePlain)).Methods(http.MethodGet)
	apiRouter.HandleFunc("/labels", p.checkAuth(p.attachUserContext(p.getLabels), ResponseTypePlain)).Methods(http.MethodGet)
	apiRouter.HandleFunc("/assignees", p.checkAuth(p.attachUserContext(p.getAssignees), ResponseTypePlain)).Methods(http.MethodGet)
	apiRouter.HandleFunc("/milestones", p.checkAuth(p.attachUserContext(p.getMilestones), ResponseTypePlain)).Methods(http.MethodGet)
	apiRouter.HandleFunc("/searchissues", p.checkAuth(p.attachUserContext(p.searchIssues), ResponseTypePlain)).Methods(http.MethodGet)
	apiRouter.HandleFunc("/lhs-data", p.checkAuth(p.attachUserContext(p.getLHSData), ResponseTypePlain)).Methods(http.MethodGet)
	apiRouter.HandleFunc("/prdetails", p.checkAuth(p.attachUserContext(p.getPrDetails), ResponseTypePlain)).Methods(http.MethodPost)
	apiRouter.HandleFunc("/issue", p.checkAuth(p.attachUserContext(p.getIssueByNumber), ResponseTypeJSON)).Methods(http.MethodGet)
	apiRouter.HandleFunc("/mergerequest", p.checkAuth(p.attachUserContext(p.getMergeRequestByNumber), ResponseTypeJSON)).Methods(http.MethodGet)
	apiRouter.HandleFunc("/settings", p.checkAuth(p.attachUserContext(p.updateSettings), ResponseTypePlain)).Methods(http.MethodPost)

	apiRouter.HandleFunc("/channel/{channel_id:[A-Za-z0-9]+}/subscriptions", p.checkAuth(p.attachUserContext(p.getChannelSubscriptions), ResponseTypeJSON)).Methods(http.MethodGet)

	adminRouter := p.router.PathPrefix("/api/v1/instance").Subrouter()
	adminRouter.Use(limitRequestBody(maxAPIRequestBodySize))
	adminRouter.HandleFunc("/edit", p.checkAuth(p.attachContext(p.handleEditInstanceDialog), ResponseTypeJSON)).Methods(http.MethodPost)
}

type Context struct {
	Ctx    context.Context
	UserID string
	Log    logger.Logger
}

func (p *Plugin) createContext(_ http.ResponseWriter, r *http.Request) (*Context, context.CancelFunc) {
	userID := r.Header.Get("Mattermost-User-ID")

	logger := logger.New(p.API).With(logger.LogContext{
		"userid": userID,
	})

	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)

	context := &Context{
		Ctx:    ctx,
		UserID: userID,
		Log:    logger,
	}

	return context, cancel
}

// HTTPHandlerFuncWithContext is http.HandleFunc but with a Context attached
type HTTPHandlerFuncWithContext func(c *Context, w http.ResponseWriter, r *http.Request)

func (p *Plugin) attachContext(handler HTTPHandlerFuncWithContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		context, cancel := p.createContext(w, r)
		defer cancel()

		handler(context, w, r)
	}
}

type UserContext struct {
	Context
	GitlabInfo *gitlab.UserInfo
}

// HTTPHandlerFuncWithUserContext is http.HandleFunc but with a UserContext attached
type HTTPHandlerFuncWithUserContext func(c *UserContext, w http.ResponseWriter, r *http.Request)

func (p *Plugin) attachUserContext(handler HTTPHandlerFuncWithUserContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		context, cancel := p.createContext(w, r)
		defer cancel()

		info, apiErr := p.getGitlabUserInfoByMattermostID(context.UserID)
		if apiErr != nil {
			p.writeAPIError(w, apiErr)
			return
		}

		context.Log = context.Log.With(logger.LogContext{
			"gitlab username": info.GitlabUsername,
			"gitlab userid":   info.GitlabUserID,
		})

		userContext := &UserContext{
			Context:    *context,
			GitlabInfo: info,
		}

		handler(userContext, w, r)
	}
}

func (p *Plugin) withRecovery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if x := recover(); x != nil {
				p.client.Log.Warn("Recovered from a panic",
					"url", r.URL.String(),
					"error", x,
					"stack", string(debug.Stack()))
			}
		}()

		next.ServeHTTP(w, r)
	})
}

// limitRequestBody rejects requests whose declared body exceeds maxBytes with 413 and caps reads of bodies
// with an unknown length, so downstream handlers that don't map read errors still can't read past the limit.
func limitRequestBody(maxBytes int64) mux.MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.ContentLength > maxBytes {
				http.Error(w, "Request body too large", http.StatusRequestEntityTooLarge)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
			next.ServeHTTP(w, r)
		})
	}
}

// requestBodyErrorStatus returns 413 when err comes from reading past a body size limit, 400 otherwise.
func requestBodyErrorStatus(err error) int {
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusBadRequest
}

func (p *Plugin) checkConfigured(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := p.isConfigured(); err != nil {
			http.Error(w, "This plugin is not configured.", http.StatusNotImplemented)
			return
		}

		next.ServeHTTP(w, r)
	})
}

func (p *Plugin) checkAuth(handler http.HandlerFunc, responseType ResponseType) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userID := r.Header.Get("Mattermost-User-ID")
		if userID == "" {
			switch responseType {
			case ResponseTypeJSON:
				p.writeAPIError(w, &APIErrorResponse{ID: "", Message: "Not authorized.", StatusCode: http.StatusUnauthorized})
			case ResponseTypePlain:
				http.Error(w, "Not authorized", http.StatusUnauthorized)
			default:
				p.client.Log.Debug("Unknown ResponseType detected")
			}
			return
		}

		handler(w, r)
	}
}

// ResponseType indicates type of response returned by api
type ResponseType string

const (
	// ResponseTypeJSON indicates that response type is json
	ResponseTypeJSON ResponseType = "JSON_RESPONSE"
	// ResponseTypePlain indicates that response type is text plain
	ResponseTypePlain ResponseType = "TEXT_RESPONSE"
)

type APIErrorResponse struct {
	ID         string `json:"id"`
	Message    string `json:"message"`
	StatusCode int    `json:"status_code"`
}

func (e *APIErrorResponse) Error() string {
	return e.Message
}

func (p *Plugin) writeAPIError(w http.ResponseWriter, err *APIErrorResponse) {
	b, _ := json.Marshal(err)
	w.WriteHeader(err.StatusCode)
	if _, err := w.Write(b); err != nil {
		p.client.Log.Warn("can't write api error http response", "err", err.Error())
	}
}

// apiErrorForGitlabError returns (message, statusCode) for GitLab client errors. For ErrNamespaceNotAllowed
// it returns the error message and 403; otherwise it returns the defaultMessage and 500.
func apiErrorForGitlabError(err error, defaultMessage string) (message string, statusCode int) {
	if err != nil && errors.Is(err, ErrNamespaceNotAllowed) {
		return err.Error(), http.StatusForbidden
	}
	return defaultMessage, http.StatusInternalServerError
}

func (p *Plugin) writeAPIResponse(w http.ResponseWriter, resp any) {
	b, jsonErr := json.Marshal(resp)
	if jsonErr != nil {
		p.client.Log.Warn("Error encoding JSON response", "err", jsonErr.Error())
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: "Encountered an unexpected error. Please try again.", StatusCode: http.StatusInternalServerError})
	}
	if _, err := w.Write(b); err != nil {
		p.client.Log.Warn("can't write response user to http", "err", err.Error())
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: "Encountered an unexpected error. Please try again.", StatusCode: http.StatusInternalServerError})
	}
}

func (p *Plugin) connectUserToGitlab(c *Context, w http.ResponseWriter, r *http.Request) {
	userID := r.Header.Get("Mattermost-User-ID")
	if userID == "" {
		http.Error(w, "Not authorized", http.StatusUnauthorized)
		return
	}

	conf, err := p.getOAuthConfig()
	if err != nil {
		c.Log.WithError(err).Warnf("Failed to get OAuth configuration")
		http.Error(w, "OAuth configuration not found", http.StatusInternalServerError)
		return
	}

	state := fmt.Sprintf("%v_%v", model.NewId()[0:15], userID)
	storedVal := state
	if flowParam := r.URL.Query().Get("flow"); flowParam == "setup" || flowParam == "oauth" {
		storedVal = state + "#" + flowParam
	}

	if _, err := p.client.KV.Set(state, []byte(storedVal)); err != nil {
		c.Log.WithError(err).Warnf("Can't store state oauth2")
		http.Error(w, "can't store state oauth2", http.StatusInternalServerError)
		return
	}

	url := conf.AuthCodeURL(state, oauth2.AccessTypeOffline)

	ch := p.oauthBroker.SubscribeOAuthComplete(userID)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()

		var errorMsg string
		select {
		case err := <-ch:
			if err != nil {
				errorMsg = err.Error()
			}
		case <-ctx.Done():
			errorMsg = "Timed out waiting for OAuth connection. Please check if the SiteURL is correct."
		}

		if errorMsg != "" {
			_, err := p.poster.DMWithAttachments(userID, &model.MessageAttachment{
				Text:  fmt.Sprintf("There was an error connecting to your GitLab: `%s` Please double check your configuration.", errorMsg),
				Color: string(flow.ColorDanger),
			})
			if err != nil {
				c.Log.WithError(err).Warnf("Failed to DM with cancel information")
			}
		}

		p.oauthBroker.UnsubscribeOAuthComplete(userID, ch)
	}()

	http.Redirect(w, r, url, http.StatusFound)
}

func (p *Plugin) completeConnectUserToGitlab(c *Context, w http.ResponseWriter, r *http.Request) {
	authedUserID := r.Header.Get("Mattermost-User-ID")
	if authedUserID == "" {
		http.Error(w, "Not authorized", http.StatusUnauthorized)
		return
	}

	var rErr error
	defer func() {
		p.oauthBroker.publishOAuthComplete(authedUserID, rErr, false)
	}()

	config := p.getConfiguration()

	conf, oauthSnapshot, err := p.getOAuthConfigWithSnapshot()
	if err != nil {
		c.Log.WithError(err).Warnf("Failed to get OAuth configuration")
		rErr = errors.Wrap(err, "OAuth configuration not found")
		http.Error(w, "OAuth configuration not found", http.StatusInternalServerError)
		return
	}

	code := r.URL.Query().Get("code")
	if len(code) == 0 {
		rErr = errors.New("missing authorization code")
		http.Error(w, "Missing authorization code", http.StatusBadRequest)
		return
	}

	state := r.URL.Query().Get("state")

	if !oauthStateRegexp.MatchString(state) {
		rErr = errors.New("invalid state format")
		http.Error(w, "Invalid OAuth state", http.StatusBadRequest)
		return
	}

	userID := strings.Split(state, "_")[1]
	if userID != authedUserID {
		rErr = errors.New("not authorized, incorrect user")
		http.Error(w, "Not authorized", http.StatusUnauthorized)
		return
	}

	var storedState []byte
	err = p.client.KV.Get(state, &storedState)
	if err != nil {
		c.Log.WithError(err).Warnf("Can't get state from store")

		rErr = errors.Wrap(err, "missing stored state")
		http.Error(w, "Missing stored OAuth state", http.StatusBadRequest)
		return
	}

	storedStateStr := string(storedState)
	var flowName string
	if parts := strings.SplitN(storedStateStr, "#", 2); len(parts) == 2 {
		storedStateStr = parts[0]
		flowName = parts[1]
	}

	if storedStateStr != state {
		rErr = errors.New("invalid state token")
		http.Error(w, "Invalid OAuth state", http.StatusBadRequest)
		return
	}

	err = p.client.KV.Delete(state)
	if err != nil {
		c.Log.WithError(err).Warnf("Failed to delete state token")

		rErr = errors.Wrap(err, "error deleting stored state")
		http.Error(w, "Error completing OAuth connection", http.StatusInternalServerError)
		return
	}

	tok, err := conf.Exchange(c.Ctx, code)
	if err != nil {
		c.Log.WithError(err).Warnf("Can't exchange state")

		rErr = errors.Wrap(err, "Failed to exchange oauth code into token")
		http.Error(w, "Error completing OAuth connection", http.StatusInternalServerError)
		return
	}

	userInfo, err := oauthSnapshot.client.GetCurrentUser(c.Ctx, userID, *tok)
	if err != nil {
		c.Log.WithError(err).Warnf("Can't retrieve user info from gitLab API")

		rErr = errors.Wrap(err, "unable to connect user to GitLab")
		http.Error(w, "Unable to connect user to GitLab", http.StatusInternalServerError)
		return
	}

	storeErr := func() error {
		mutex, mutexErr := cluster.NewMutex(p.API, userID+ConnectMutexKey)
		if mutexErr != nil {
			c.Log.WithError(mutexErr).Warnf("Can't create connect mutex")
			return mutexErr
		}
		if lockErr := mutex.LockWithContext(c.Ctx); lockErr != nil {
			c.Log.WithError(lockErr).Warnf("Can't acquire connect mutex")
			return lockErr
		}
		defer mutex.Unlock()

		// The previous mapping must be gone before the new user info replaces the
		// only record of the previous username.
		previousUserInfo, loadErr := p.loadGitlabUserInfo(userID)
		if loadErr != nil {
			c.Log.WithError(loadErr).Warnf("Can't load previous user info")
			return loadErr
		}
		if previousUserInfo != nil && previousUserInfo.GitlabUsername != "" && previousUserInfo.GitlabUsername != userInfo.GitlabUsername {
			if err = p.deleteGitlabToUserIDMappingIfOwned(previousUserInfo.GitlabUsername, userID); err != nil {
				c.Log.WithError(err).Warnf("Can't delete previous GitLab to user id mapping")
				return err
			}
		}

		if err = p.storeGitlabUserInfo(userInfo); err != nil {
			c.Log.WithError(err).Warnf("Can't store user info")
			return err
		}

		if err = p.storeGitlabUserToken(userInfo.UserID, tok, oauthSnapshot.instanceURL); err != nil {
			c.Log.WithError(err).Warnf("Can't store user token")
			return err
		}

		if err = p.storeGitlabToUserIDMapping(userInfo.GitlabUsername, userID); err != nil {
			c.Log.WithError(err).Warnf("Can't store GitLab to user id mapping")
		}
		return nil
	}()
	if storeErr != nil {
		rErr = errors.Wrap(storeErr, "Unable to connect user to GitLab")
		http.Error(w, "Unable to connect user to GitLab", http.StatusInternalServerError)
		return
	}

	if err = p.storeGitlabIDToUserIDMapping(userInfo.GitlabUsername, userInfo.GitlabUserID); err != nil {
		c.Log.WithError(err).Warnf("Can't store GitLab to GitLab id mapping")
	}

	var advanced bool
	var flowErr error
	if p.flowManager != nil {
		targetFlow := flowName
		if targetFlow == "" {
			targetFlow = "setup"
		}
		advanced, flowErr = p.flowManager.AdvanceOnOAuthConnect(authedUserID, targetFlow)
		if flowErr != nil {
			c.Log.WithError(flowErr).Warnf("Failed to advance setup wizard on OAuth connect")
		}
	}

	if flowErr != nil && advanced {
		recoveryMessage := "Your GitLab account was connected, but setup could not continue automatically.\n"
		if isSysAdmin, _ := p.isAuthorizedSysAdmin(userID); isSysAdmin {
			recoveryMessage += "To complete webhook configuration, run `/gitlab setup webhook`."
		} else {
			recoveryMessage += "Please contact a System Admin with the required GitLab permissions to complete webhook configuration."
		}
		if err := p.CreateBotDMPost(userID, recoveryMessage, ""); err != nil {
			c.Log.WithError(err).Warnf("Can't send wizard recovery message with bot dm")
		}
	} else if !advanced {
		// Only post introduction message if no setup wizard is running
		// Post intro post
		message := fmt.Sprintf("#### Welcome to the Mattermost GitLab Plugin!\n"+
			"You've connected your Mattermost account to %s on GitLab. Read about the features of this plugin below:\n\n"+
			"##### Daily Reminders\n"+
			"The first time you log in each day, you will get a post right here letting you know what messages you need to read and what merge requests are awaiting your review.\n"+
			"Turn off reminders with `/gitlab settings reminders off`.\n\n"+
			"##### Notifications\n"+
			"When someone mentions you, requests your review, comments on or modifies one of your merge requests/issues, or assigns you, you'll get a post here about it.\n"+
			"Turn off notifications with `/gitlab settings notifications off`.\n\n"+
			"##### Sidebar Buttons\n"+
			"Check out the buttons in the left-hand sidebar of Mattermost.\n"+
			"* The first button tells you how many merge requests you are assigned to.\n"+
			"* The second shows the number of merge requests that are awaiting your review.\n"+
			"* The third shows the number of issues you are assigned to.\n"+
			"* The fourth tracks the number of todos you have.\n"+
			"* The fifth will refresh the numbers.\n\n"+
			"Click on them!\n\n"+
			"##### Slash Commands\n"+
			strings.ReplaceAll(commandHelp, "|", "`"), userInfo.GitlabUsername)

		if err := p.CreateBotDMPost(userID, message, "custom_git_welcome"); err != nil {
			c.Log.WithError(err).Warnf("Can't send help message with bot dm")
		}
	}

	effective := p.resolveEffectiveConfigOrDefault(config)

	p.client.Frontend.PublishWebSocketEvent(
		WsEventConnect,
		map[string]any{
			"connected":        true,
			"gitlab_username":  userInfo.GitlabUsername,
			"gitlab_client_id": effective.ClientID,
			"gitlab_url":       effective.GitlabURL,
			"organization":     config.GitlabGroup,
		},
		&model.WebsocketBroadcast{UserId: userID},
	)

	html := `
<!DOCTYPE html>
<html>
	<head>
		<script>
			window.close();
		</script>
	</head>
	<body>
		<p>Completed connecting to GitLab. Please close this window.</p>
	</body>
</html>
`

	w.Header().Set("Content-Type", "text/html")
	if _, err := w.Write([]byte(html)); err != nil {
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: ">Completed connecting to GitLab. Please close this window.", StatusCode: http.StatusInternalServerError})
	}
}

type ConnectedResponse struct {
	Connected         bool                 `json:"connected"`
	EnableLeftSidebar bool                 `json:"left_sidebar_enabled"`
	GitlabUsername    string               `json:"gitlab_username"`
	GitlabClientID    string               `json:"gitlab_client_id"`
	GitlabURL         string               `json:"gitlab_url,omitempty"`
	Organization      string               `json:"organization"`
	Settings          *gitlab.UserSettings `json:"settings"`
}

type GitlabUserRequest struct {
	UserID string `json:"user_id"`
}

type GitlabUserResponse struct {
	Username string `json:"username"`
}

func (p *Plugin) getGitlabUser(c *Context, w http.ResponseWriter, r *http.Request) {
	req := &GitlabUserRequest{}
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&req); err != nil || req.UserID == "" {
		statusCode := http.StatusBadRequest
		if err != nil {
			c.Log.WithError(err).Warnf("Error decoding JSON body")
			statusCode = requestBodyErrorStatus(err)
		}
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: "Please provide a JSON object with a non-blank user_id field.", StatusCode: statusCode})
		return
	}

	userInfo, apiErr := p.getGitlabUserInfoByMattermostID(req.UserID)
	if apiErr != nil {
		if apiErr.ID == APIErrorIDNotConnected {
			p.writeAPIError(w, &APIErrorResponse{ID: "", Message: "User is not connected to a GitLab account.", StatusCode: http.StatusNotFound})
		} else {
			p.writeAPIError(w, apiErr)
		}
		return
	}

	if userInfo == nil {
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: "User is not connected to a GitLab account.", StatusCode: http.StatusNotFound})
		return
	}

	p.writeAPIResponse(w, &GitlabUserResponse{Username: userInfo.GitlabUsername})
}

func (p *Plugin) getConnected(c *Context, w http.ResponseWriter, r *http.Request) {
	config := p.getConfiguration()
	effective := p.resolveEffectiveConfigOrDefault(config)

	resp := &ConnectedResponse{
		Connected:         false,
		EnableLeftSidebar: config.EnableLeftSidebar,
		GitlabURL:         effective.GitlabURL,
		Organization:      config.GitlabGroup,
	}

	info, _ := p.getGitlabUserInfoByMattermostID(c.UserID)
	if info != nil {
		resp.Connected = true
		resp.GitlabUsername = info.GitlabUsername
		resp.GitlabClientID = effective.ClientID
		resp.Settings = info.Settings

		if info.Settings.DailyReminder && r.URL.Query().Get("reminder") == "true" {
			lastPostAt := info.LastToDoPostAt

			var timezone *time.Location
			offset, _ := strconv.Atoi(r.Header.Get("X-Timezone-Offset"))
			timezone = time.FixedZone("local", -60*offset)

			// Post to do message if it's the next day and been more than an hour since the last post
			now := model.GetMillis()
			nt := time.Unix(now/1000, 0).In(timezone)
			lt := time.Unix(lastPostAt/1000, 0).In(timezone)
			if nt.Sub(lt).Hours() >= 1 && (nt.Day() != lt.Day() || nt.Month() != lt.Month() || nt.Year() != lt.Year()) {
				p.PostToDo(c.Ctx, info)
				info.LastToDoPostAt = now
				if err := p.storeGitlabUserInfo(info); err != nil {
					c.Log.WithError(err).Warnf("Can't store user info")
				}
			}
		}
	}

	p.writeAPIResponse(w, resp)
}

func (p *Plugin) getPrDetails(c *UserContext, w http.ResponseWriter, r *http.Request) {
	var prList []*gitlab.PRDetails
	if err := json.NewDecoder(r.Body).Decode(&prList); err != nil {
		c.Log.WithError(err).Warnf("Error decoding PRDetails JSON body")
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: fmt.Sprintf("Error decoding PRDetails JSON body. Error: %s", err.Error()), StatusCode: requestBodyErrorStatus(err)})
		return
	}
	var result []*gitlab.PRDetails
	err := p.useGitlabClient(c.GitlabInfo, func(info *gitlab.UserInfo, client gitlab.Gitlab, token *oauth2.Token) error {
		resp, err := client.GetYourPrDetails(c.Ctx, c.Log, info, token, prList)
		if err != nil {
			return err
		}
		result = resp
		return nil
	})
	if err != nil {
		c.Log.WithError(err).Warnf("Can't list merge-request details in GitLab API")
		msg, code := apiErrorForGitlabError(err, "Can't list merge-request details in GitLab API.")
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: msg, StatusCode: code})
		return
	}

	p.writeAPIResponse(w, result)
}

func (p *Plugin) getLHSData(c *UserContext, w http.ResponseWriter, r *http.Request) {
	var result *gitlab.LHSContent
	err := p.useGitlabClient(c.GitlabInfo, func(info *gitlab.UserInfo, client gitlab.Gitlab, token *oauth2.Token) error {
		resp, err := client.GetLHSData(c.Ctx, info, token)
		if err != nil {
			return err
		}
		result = resp
		return nil
	})
	if err != nil {
		c.Log.WithError(err).Warnf("Unable to list issue where assignee in GitLab API")
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: "Unable to list issue in GitLab API.", StatusCode: http.StatusInternalServerError})
		return
	}

	p.writeAPIResponse(w, result)
}

func (p *Plugin) createIssue(c *UserContext, w http.ResponseWriter, r *http.Request) {
	var issue *gitlab.IssueRequest

	if err := json.NewDecoder(r.Body).Decode(&issue); err != nil {
		c.Log.WithError(err).Warnf("There was an error while creating the issue")
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: fmt.Sprintf("There was an error while creating the issue. Error: %s", err.Error()), StatusCode: requestBodyErrorStatus(err)})
		return
	}

	var post *model.Post
	var appErr *model.AppError
	permalink := ""
	if issue.PostID != "" {
		post, appErr = p.API.GetPost(issue.PostID)
		if appErr != nil {
			p.writeAPIError(w, &APIErrorResponse{ID: "", Message: fmt.Sprintf("failed to load post %s", issue.PostID), StatusCode: http.StatusInternalServerError})
			return
		}
		if post == nil {
			p.writeAPIError(w, &APIErrorResponse{ID: "", Message: fmt.Sprintf("failed to load post %s : not found", issue.PostID), StatusCode: http.StatusNotFound})
			return
		}
		if !p.client.User.HasPermissionToChannel(c.UserID, post.ChannelId, model.PermissionCreatePost) {
			p.writeAPIError(w, &APIErrorResponse{ID: "", Message: "Not authorized to post in this channel.", StatusCode: http.StatusForbidden})
			return
		}
		permalink = p.getPermalink(issue.PostID)
	}

	auditRec := plugin.MakeAuditRecord("createIssue", model.AuditStatusFail)
	defer p.API.LogAuditRec(auditRec)

	auditParams := CreateIssueAuditParams{
		MattermostUserID: c.UserID,
		ProjectID:        issue.ProjectID,
	}

	model.AddEventParameterAuditableToAuditRec(auditRec, "create_issue", auditParams)
	auditRec.Actor.UserId = c.UserID

	var result *internGitlab.Issue
	err := p.useGitlabClient(c.GitlabInfo, func(info *gitlab.UserInfo, client gitlab.Gitlab, token *oauth2.Token) error {
		resp, err := client.CreateIssue(c.Ctx, c.GitlabInfo, issue, token)
		if err != nil {
			return err
		}
		result = resp
		return nil
	})
	if err != nil {
		auditRec.AddErrorDesc(err.Error())
		c.Log.WithError(err).Warnf("can't create issue in GitLab")
		msg, code := apiErrorForGitlabError(err, "unable to create issue in GitLab.")
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: msg, StatusCode: code})
		return
	}

	auditRec.Success()
	auditRec.AddEventResultState(CreateIssueAuditResult{IssueIID: result.IID})

	rootID := issue.PostID
	channelID := issue.ChannelID
	message := fmt.Sprintf("Created GitLab issue [#%v](%v)", result.IID, result.WebURL)
	if post != nil {
		if post.RootId != "" {
			rootID = post.RootId
		}
		channelID = post.ChannelId
		message += fmt.Sprintf(" from a [message](%s)", permalink)
	}

	reply := &model.Post{
		Message:   message,
		ChannelId: channelID,
		RootId:    rootID,
		UserId:    p.BotUserID,
	}

	if post != nil {
		_, appErr = p.API.CreatePost(reply)
	} else {
		p.API.SendEphemeralPost(c.UserID, reply)
	}
	if appErr != nil {
		c.Log.WithError(appErr).Warnf("failed to create notification post")
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: fmt.Sprintf("failed to create notification post, postID: %s, channelID: %s", issue.PostID, channelID), StatusCode: http.StatusInternalServerError})
		return
	}

	p.writeAPIResponse(w, result)
}

func (p *Plugin) attachCommentToIssue(c *UserContext, w http.ResponseWriter, r *http.Request) {
	var issue *gitlab.IssueRequest

	if err := json.NewDecoder(r.Body).Decode(&issue); err != nil {
		c.Log.WithError(err).Warnf("There was an error while attaching a comment to the issue")
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: fmt.Sprintf("There was an error while attaching a comment to the issue. Error: %s", err.Error()), StatusCode: requestBodyErrorStatus(err)})
		return
	}

	if err := p.validateCommentBody(issue); err != nil {
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: err.Error(), StatusCode: http.StatusBadRequest})
		return
	}

	if err := p.validateWebURL(issue.WebURL); err != nil {
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: err.Error(), StatusCode: http.StatusBadRequest})
		return
	}

	post, appErr := p.API.GetPost(issue.PostID)
	if appErr != nil {
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: fmt.Sprintf("failed to load post %s", issue.PostID), StatusCode: appErr.StatusCode})
		return
	}
	if post == nil {
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: fmt.Sprintf("failed to load post %s : not found", issue.PostID), StatusCode: http.StatusNotFound})
		return
	}

	if !p.client.User.HasPermissionToChannel(c.UserID, post.ChannelId, model.PermissionCreatePost) {
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: "Not authorized to post in this channel.", StatusCode: http.StatusForbidden})
		return
	}

	commentUsername, apiErr := p.getUsername(post.UserId)
	if apiErr != nil {
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: fmt.Sprintf("failed to get username. Error: %s", apiErr.Message), StatusCode: apiErr.StatusCode})
		return
	}

	permalink := p.getPermalink(issue.PostID)

	auditParams := AttachCommentToIssueAuditParams{
		MattermostUserID: c.UserID,
		ProjectID:        issue.ProjectID,
	}

	auditRec := plugin.MakeAuditRecord("attachCommentToIssue", model.AuditStatusFail)
	defer p.API.LogAuditRec(auditRec)
	auditRec.Actor.UserId = c.UserID
	model.AddEventParameterAuditableToAuditRec(auditRec, "attach_comment_to_issue", auditParams)

	var result *internGitlab.Note
	err := p.useGitlabClient(c.GitlabInfo, func(info *gitlab.UserInfo, client gitlab.Gitlab, token *oauth2.Token) error {
		resp, err := client.AttachCommentToIssue(c.Ctx, c.GitlabInfo, issue, permalink, commentUsername, token)
		if err != nil {
			return err
		}
		result = resp
		return nil
	})
	if err != nil {
		auditRec.AddErrorDesc(err.Error())
		c.Log.WithError(err).Warnf("can't add comment to issue in GitLab")
		msg, code := apiErrorForGitlabError(err, "unable to add comment to issue in GitLab.")
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: msg, StatusCode: code})
		return
	}

	auditRec.Success()
	auditRec.AddEventResultState(AttachCommentToIssueAuditResult{NoteID: result.ID})

	rootID := issue.PostID
	if post.RootId != "" {
		// The original post was a reply
		rootID = post.RootId
	}

	permalinkReplyMessage := fmt.Sprintf("[Message](%s) attached to GitLab issue [#%d](%s)", permalink, issue.IID, issue.WebURL)
	reply := &model.Post{
		Message:   permalinkReplyMessage,
		ChannelId: post.ChannelId,
		RootId:    rootID,
		UserId:    p.BotUserID,
	}

	_, appErr = p.API.CreatePost(reply)
	if appErr != nil {
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: fmt.Sprintf("failed to create notification post %s", issue.PostID), StatusCode: appErr.StatusCode})
		return
	}
	p.writeAPIResponse(w, result)
}

func (p *Plugin) validateCommentBody(issue *gitlab.IssueRequest) error {
	if issue.PostID == "" {
		return errors.Errorf("please provide a valid post id")
	}

	if issue.IID == 0 {
		return errors.Errorf("please provide a valid post iid")
	}

	if issue.Comment == "" {
		return errors.Errorf("please provide a valid non empty comment")
	}
	return nil
}

func (p *Plugin) validateWebURL(webURL string) error {
	config := p.getConfiguration()
	configURL, err := url.Parse(config.GitlabURL)
	if err != nil {
		return errors.Errorf("invalid GitLab URL configuration")
	}

	parsedURL, err := url.Parse(webURL)
	if err != nil || parsedURL.Host == "" {
		return errors.Errorf("invalid web_url")
	}

	if hasInvalidURLChars(webURL) {
		return errors.Errorf("invalid web_url")
	}

	if !strings.EqualFold(parsedURL.Scheme, configURL.Scheme) || !strings.EqualFold(parsedURL.Host, configURL.Host) {
		return errors.Errorf("web_url must be a URL under the configured GitLab instance (%s)", config.GitlabURL)
	}

	configPath := strings.TrimRight(configURL.Path, "/") + "/"
	if !strings.HasPrefix(parsedURL.Path, configPath) {
		return errors.Errorf("web_url must be a URL under the configured GitLab instance (%s)", config.GitlabURL)
	}

	return nil
}

func hasInvalidURLChars(rawURL string) bool {
	for _, r := range rawURL {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return true
		}
		switch r {
		case '(', ')', '[', ']', '<', '>', '`', '"', '\\':
			return true
		}
	}
	return false
}

func (p *Plugin) getPermalink(postID string) string {
	return getSiteURL(p.client) + "/" + path.Join("_redirect", "pl", postID)
}

func (p *Plugin) searchIssues(c *UserContext, w http.ResponseWriter, r *http.Request) {
	search := r.FormValue(queryParamSearch)

	var result []*internGitlab.Issue
	err := p.useGitlabClient(c.GitlabInfo, func(info *gitlab.UserInfo, client gitlab.Gitlab, token *oauth2.Token) error {
		resp, err := client.SearchIssues(c.Ctx, c.GitlabInfo, search, token)
		if err != nil {
			return err
		}
		result = resp
		return nil
	})
	if err != nil {
		c.Log.WithError(err).Warnf("unable to search issues in GitLab")
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: fmt.Sprintf("unable to search issues in GitLab. Error: %s", err.Error()), StatusCode: http.StatusInternalServerError})
		return
	}

	p.writeAPIResponse(w, result)
}

func (p *Plugin) getYourProjects(c *UserContext, w http.ResponseWriter, r *http.Request) {
	var result []*internGitlab.Project
	err := p.useGitlabClient(c.GitlabInfo, func(info *gitlab.UserInfo, client gitlab.Gitlab, token *oauth2.Token) error {
		resp, err := client.GetYourProjects(c.Ctx, c.GitlabInfo, token)
		if err != nil {
			return err
		}
		result = resp
		return nil
	})
	if err != nil {
		c.Log.WithError(err).Warnf("can't list projects in GitLab")
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: "Unable to list projects in GitLab.", StatusCode: http.StatusInternalServerError})
		return
	}

	p.writeAPIResponse(w, result)
}

func (p *Plugin) getLabels(c *UserContext, w http.ResponseWriter, r *http.Request) {
	projectID := r.URL.Query().Get(queryParamProjectID)
	var result []*internGitlab.Label
	err := p.useGitlabClient(c.GitlabInfo, func(info *gitlab.UserInfo, client gitlab.Gitlab, token *oauth2.Token) error {
		resp, err := client.GetLabels(c.Ctx, c.GitlabInfo, projectID, token)
		if err != nil {
			return err
		}
		result = resp
		return nil
	})
	if err != nil {
		c.Log.WithError(err).Warnf("can't list labels of project in GitLab")
		msg, code := apiErrorForGitlabError(err, "unable to list labels in GitLab.")
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: msg, StatusCode: code})
		return
	}

	p.writeAPIResponse(w, result)
}

func (p *Plugin) getMilestones(c *UserContext, w http.ResponseWriter, r *http.Request) {
	projectID := r.URL.Query().Get(queryParamProjectID)
	var result []*internGitlab.Milestone
	err := p.useGitlabClient(c.GitlabInfo, func(info *gitlab.UserInfo, client gitlab.Gitlab, token *oauth2.Token) error {
		resp, err := client.GetMilestones(c.Ctx, c.GitlabInfo, projectID, token)
		if err != nil {
			return err
		}
		result = resp
		return nil
	})
	if err != nil {
		c.Log.WithError(err).Warnf("can't list milestones of project in GitLab")
		msg, code := apiErrorForGitlabError(err, "unable to list milestones in GitLab.")
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: msg, StatusCode: code})
		return
	}

	p.writeAPIResponse(w, result)
}

func (p *Plugin) getAssignees(c *UserContext, w http.ResponseWriter, r *http.Request) {
	projectID := r.URL.Query().Get(queryParamProjectID)
	var result []*internGitlab.ProjectMember
	err := p.useGitlabClient(c.GitlabInfo, func(info *gitlab.UserInfo, client gitlab.Gitlab, token *oauth2.Token) error {
		resp, err := client.GetProjectMembers(c.Ctx, c.GitlabInfo, projectID, token)
		if err != nil {
			return err
		}
		result = resp
		return nil
	})
	if err != nil {
		c.Log.WithError(err).Warnf("can't list assignees of the project in GitLab")
		msg, code := apiErrorForGitlabError(err, "unable to list assignees in GitLab.")
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: msg, StatusCode: code})
		return
	}

	p.writeAPIResponse(w, result)
}

func (p *Plugin) postToDo(c *UserContext, w http.ResponseWriter, r *http.Request) {
	_, text, err := p.GetToDo(c.Ctx, c.GitlabInfo)
	if err != nil {
		c.Log.WithError(err).Warnf("Can't get todo")
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: "Encountered an error getting the to do items.", StatusCode: http.StatusUnauthorized})
		return
	}

	if err := p.CreateBotDMPost(c.UserID, text, "custom_git_todo"); err != nil {
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: "Encountered an error posting the to do items.", StatusCode: http.StatusUnauthorized})
	}

	p.writeAPIResponse(w, struct{ status string }{status: "OK"})
}

func (p *Plugin) updateSettings(c *UserContext, w http.ResponseWriter, r *http.Request) {
	var settings *gitlab.UserSettings
	err := json.NewDecoder(r.Body).Decode(&settings)
	if err != nil {
		http.Error(w, "Invalid request body", requestBodyErrorStatus(err))
		return
	}
	if settings == nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	info, apiErr := p.getGitlabUserInfoByMattermostID(c.UserID)
	if apiErr != nil {
		p.writeAPIError(w, apiErr)
		return
	}

	info.Settings = settings

	if err := p.storeGitlabUserInfo(info); err != nil {
		c.Log.WithError(err).Errorf("can't store GitLab user info when update settings")
		http.Error(w, "Encountered error updating settings", http.StatusInternalServerError)
	}

	p.writeAPIResponse(w, info.Settings)
}

func (p *Plugin) getIssueByNumber(c *UserContext, w http.ResponseWriter, r *http.Request) {
	owner := r.FormValue("owner")
	repo := r.FormValue("repo")
	issueID, err := strconv.Atoi(r.FormValue("number"))
	if err != nil {
		c.Log.WithError(err).Warnf("Unable to convert issueID into int")
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: "Unable to convert issueID into int.", StatusCode: http.StatusInternalServerError})
		return
	}

	var result *gitlab.Issue
	if cErr := p.useGitlabClient(c.GitlabInfo, func(info *gitlab.UserInfo, client gitlab.Gitlab, token *oauth2.Token) error {
		issue, err := client.GetIssueByID(c.Ctx, c.GitlabInfo, owner, repo, issueID, token)
		if err != nil {
			return err
		}
		result = issue
		return nil
	}); cErr != nil {
		c.Log.WithError(cErr).Warnf("Unable to get issue in GitLab API")
		msg, code := apiErrorForGitlabError(cErr, "Unable to get issue in GitLab API.")
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: msg, StatusCode: code})
		return
	}

	p.writeAPIResponse(w, result)
}

func (p *Plugin) getMergeRequestByNumber(c *UserContext, w http.ResponseWriter, r *http.Request) {
	owner := r.FormValue("owner")
	repo := r.FormValue("repo")
	mergeRequestID, err := strconv.Atoi(r.FormValue("number"))
	if err != nil {
		c.Log.WithError(err).Warnf("Unable to convert mergeRequestID into int")
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: "Unable to convert mergeRequestID into int.", StatusCode: http.StatusInternalServerError})
		return
	}

	var result *gitlab.MergeRequest
	if cErr := p.useGitlabClient(c.GitlabInfo, func(info *gitlab.UserInfo, client gitlab.Gitlab, token *oauth2.Token) error {
		mergeRequest, err := client.GetMergeRequestByID(c.Ctx, c.GitlabInfo, owner, repo, mergeRequestID, token)
		if err != nil {
			return err
		}
		result = mergeRequest
		return nil
	}); cErr != nil {
		c.Log.WithError(cErr).Warnf("Unable to get merge request in GitLab API")
		msg, code := apiErrorForGitlabError(cErr, "Unable to get merge request in GitLab API.")
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: msg, StatusCode: code})
		return
	}

	p.writeAPIResponse(w, result)
}

type SubscriptionResponse struct {
	RepositoryName string   `json:"repository_name"`
	RepositoryURL  string   `json:"repository_url"`
	Features       []string `json:"features"`
	CreatorID      string   `json:"creator_id"`
}

func subscriptionsToResponse(config *configuration, subscriptions []*subscription.Subscription) []SubscriptionResponse {
	gitlabURL, _ := url.Parse(config.GitlabURL)

	subscriptionResponses := make([]SubscriptionResponse, 0, len(subscriptions))

	for _, subscription := range subscriptions {
		features := []string{}
		if len(subscription.Features) > 0 {
			features = strings.Split(subscription.Features, ",")
		}

		repositoryURL := *gitlabURL
		repositoryURL.Path = path.Join(gitlabURL.EscapedPath(), subscription.Repository)

		subscriptionResponses = append(subscriptionResponses, SubscriptionResponse{
			RepositoryName: subscription.Repository,
			RepositoryURL:  repositoryURL.String(),
			Features:       features,
			CreatorID:      subscription.CreatorID,
		})
	}

	return subscriptionResponses
}

func (p *Plugin) getChannelSubscriptions(c *UserContext, w http.ResponseWriter, r *http.Request) {
	vars := mux.Vars(r)
	channelID := vars["channel_id"]

	if !p.client.User.HasPermissionToChannel(c.UserID, channelID, model.PermissionReadChannel) {
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: "Not authorized.", StatusCode: http.StatusUnauthorized})
		return
	}

	config := p.getConfiguration()
	subscriptions, err := p.GetSubscriptionsByChannel(channelID)
	if err != nil {
		p.client.Log.Warn("unable to get subscriptions by channel", "err", err.Error())
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: "Unable to get subscriptions by channel.", StatusCode: http.StatusInternalServerError})
		return
	}

	resp := subscriptionsToResponse(config, subscriptions)

	b, err := json.Marshal(resp)
	if err != nil {
		p.client.Log.Warn("failed to marshal channel subscriptions response", "err", err.Error())
		p.writeAPIError(w, &APIErrorResponse{ID: "", Message: "Encountered an unexpected error. Please try again.", StatusCode: http.StatusInternalServerError})
	} else if _, err := w.Write(b); err != nil {
		p.client.Log.Warn("can't write api error http response", "err", err.Error())
	}
}

func (p *Plugin) handleEditInstanceDialog(c *Context, w http.ResponseWriter, r *http.Request) {
	isSysAdmin, sysErr := p.isAuthorizedSysAdmin(c.UserID)
	if sysErr != nil {
		p.client.Log.Warn("Failed to check if user is System Admin", "error", sysErr.Error())
		p.writeAPIError(w, &APIErrorResponse{Message: "Error checking user's permissions.", StatusCode: http.StatusInternalServerError})
		return
	}
	if !isSysAdmin {
		p.writeAPIError(w, &APIErrorResponse{Message: "Only System Admins are allowed to manage instances.", StatusCode: http.StatusForbidden})
		return
	}

	var req model.SubmitDialogRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		p.writeAPIError(w, &APIErrorResponse{Message: "Invalid dialog submission.", StatusCode: http.StatusBadRequest})
		return
	}

	if req.Cancelled {
		w.WriteHeader(http.StatusOK)
		return
	}

	instanceName := strings.TrimSpace(req.State)

	gitlabURL, _ := req.Submission["gitlab_url"].(string)
	gitlabURL = strings.TrimSpace(gitlabURL)
	clientID, _ := req.Submission["client_id"].(string)
	clientID = strings.TrimSpace(clientID)
	clientSecret, _ := req.Submission["client_secret"].(string)
	clientSecret = strings.TrimSpace(clientSecret)

	fieldErrors := map[string]string{}
	if err := isValidURL(gitlabURL); err != nil {
		fieldErrors["gitlab_url"] = err.Error()
	}
	if len(clientID) < 64 {
		fieldErrors["client_id"] = "Client ID should be at least 64 characters long"
	}
	if clientSecret != "" && len(clientSecret) < 64 {
		fieldErrors["client_secret"] = "Client Secret should be at least 64 characters long"
	}

	if len(fieldErrors) > 0 {
		p.writeDialogResponse(w, &model.SubmitDialogResponse{Errors: fieldErrors})
		return
	}

	updated := &InstanceConfiguration{
		GitlabURL:               gitlabURL,
		GitlabOAuthClientID:     clientID,
		GitlabOAuthClientSecret: clientSecret,
	}
	if err := p.updateInstance(instanceName, updated); err != nil {
		if errors.Is(err, ErrOAuthSecretRequiredForURLChange) {
			p.writeDialogResponse(w, &model.SubmitDialogResponse{
				Errors: map[string]string{
					"client_secret": ErrOAuthSecretRequiredForURLChange.Error(),
				},
			})
			return
		}
		p.writeDialogResponse(w, &model.SubmitDialogResponse{Error: err.Error()})
		return
	}

	if req.ChannelId != "" {
		p.client.Post.SendEphemeralPost(c.UserID, &model.Post{
			ChannelId: req.ChannelId,
			Message:   fmt.Sprintf("Instance '%s' has been updated.", instanceName),
		})
	}

	p.writeDialogResponse(w, &model.SubmitDialogResponse{})
}

func (p *Plugin) writeDialogResponse(w http.ResponseWriter, resp *model.SubmitDialogResponse) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		p.client.Log.Warn("failed to encode dialog response", "error", err.Error())
	}
}
