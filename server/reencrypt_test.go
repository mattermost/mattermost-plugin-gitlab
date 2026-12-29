// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"

	"github.com/mattermost/mattermost-plugin-gitlab/server/gitlab"
)

const (
	// 32-byte keys required by AES.
	testOldEncryptionKey = "oldKey0123456789012345678901234x"
	testNewEncryptionKey = "newKey0123456789012345678901234x"
	testUserID           = "testUserID"
	testGitlabUsername   = "testGitlabUser"
	testGitlabUserID     = 42
)

// isNilBytes matches KVSetWithOptions calls with nil payload (i.e. Delete operations).
var isNilBytes = mock.MatchedBy(func(b []byte) bool { return b == nil })

// isNonNilBytes matches KVSetWithOptions calls with a non-nil payload (i.e. Set operations).
var isNonNilBytes = mock.MatchedBy(func(b []byte) bool { return b != nil })

func makeReencryptPlugin(t *testing.T, api *plugintest.API) *Plugin {
	t.Helper()
	p := &Plugin{
		configuration: &configuration{
			EncryptionKey: testNewEncryptionKey,
		},
		BotUserID: "bot-user-id",
	}
	p.SetAPI(api)
	p.client = pluginapi.NewClient(api, p.Driver)
	return p
}

func encryptedTokenWithKey(t *testing.T, key string) []byte {
	t.Helper()
	token := &oauth2.Token{AccessToken: "test-access-token", TokenType: "Bearer"}
	tokenJSON, err := json.Marshal(token)
	require.NoError(t, err)
	encrypted, err := encrypt([]byte(key), string(tokenJSON))
	require.NoError(t, err)
	return []byte(encrypted)
}

func marshaledUserInfo(t *testing.T) []byte {
	t.Helper()
	info := gitlab.UserInfo{
		UserID:         testUserID,
		GitlabUsername: testGitlabUsername,
		GitlabUserID:   testGitlabUserID,
	}
	b, err := json.Marshal(info)
	require.NoError(t, err)
	return b
}

// mockForceDisconnectUser sets up the mocks for a forceDisconnectUser call where user info
// is available. All expectations use Maybe() since forceDisconnectUser is best-effort.
func mockForceDisconnectUser(t *testing.T, api *plugintest.API, userID string) {
	t.Helper()
	infoKey := userID + GitlabUserInfoKey
	api.On("KVGet", infoKey).Return(marshaledUserInfo(t), nil).Maybe()
	// Delete token and info via KVSetWithOptions with nil payload.
	api.On("KVSetWithOptions", userID+GitlabUserTokenKey, isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Maybe()
	api.On("KVSetWithOptions", userID+GitlabUserInfoKey, isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Maybe()
	// Username and GitLab ID mapping deletes.
	api.On("KVCompareAndDelete", testGitlabUsername+GitlabUsernameKey, []byte(userID)).Return(true, nil).Maybe()
	api.On("KVSetWithOptions", fmt.Sprintf("%d%s", testGitlabUserID, GitlabIDUsernameKey), isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Maybe()
	api.On("GetUser", userID).Return(&model.User{Props: model.StringMap{"git_user": testGitlabUsername}}, nil).Maybe()
	api.On("UpdateUser", mock.Anything).Return(&model.User{}, nil).Maybe()
	api.On("PublishWebSocketEvent", WsEventDisconnect, mock.Anything, mock.Anything).Return(nil).Maybe()
	api.On("GetDirectChannel", userID, "bot-user-id").Return(&model.Channel{Id: "dm-ch"}, nil).Maybe()
	api.On("CreatePost", mock.Anything).Return(&model.Post{}, nil).Maybe()
}

// mockCommonLogCalls silences log calls that are not under test.
func mockCommonLogCalls(api *plugintest.API) {
	api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Maybe()
	api.On("LogInfo", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Maybe()
}

// ---------------------------------------------------------------------------
// TestUnpad_StrictValidation
// ---------------------------------------------------------------------------

func TestUnpad_StrictValidation(t *testing.T) {
	t.Run("empty input returns error", func(t *testing.T) {
		_, err := unpad([]byte{})
		require.Error(t, err)
	})

	t.Run("padding value zero is rejected", func(t *testing.T) {
		src := []byte{0x41, 0x42, 0x00}
		_, err := unpad(src)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unpad error")
	})

	t.Run("padding value exceeding block size is rejected", func(t *testing.T) {
		// Last byte claims 17 bytes of padding (> aes.BlockSize=16).
		src := make([]byte, 32)
		src[31] = 17
		_, err := unpad(src)
		require.Error(t, err)
	})

	t.Run("mismatched padding bytes are rejected", func(t *testing.T) {
		// Last byte claims 4 bytes of padding, but the third-from-last byte is wrong.
		src := []byte{0x41, 0x42, 0x03, 0x04, 0x04, 0x04}
		_, err := unpad(src)
		require.Error(t, err)
	})

	t.Run("valid PKCS7 padding succeeds", func(t *testing.T) {
		src := []byte{0x41, 0x42, 0x03, 0x03, 0x03}
		result, err := unpad(src)
		require.NoError(t, err)
		assert.Equal(t, []byte{0x41, 0x42}, result)
	})

	t.Run("wrong-key decrypt is caught by unpad or JSON validation", func(t *testing.T) {
		// Encrypt with old key, attempt to decrypt with new key. In the vast majority
		// of cases unpad rejects the garbage. On the ~0.4% chance that random garbage
		// has valid PKCS7 padding, the result will not be valid JSON.
		token := &oauth2.Token{AccessToken: "secret-token", TokenType: "Bearer"}
		tokenJSON, marshalErr := json.Marshal(token)
		require.NoError(t, marshalErr)
		ciphertext, encErr := encrypt([]byte(testOldEncryptionKey), string(tokenJSON))
		require.NoError(t, encErr)

		plain, decErr := decrypt([]byte(testNewEncryptionKey), ciphertext)
		if decErr != nil {
			return // unpad correctly rejected the garbage — most common path
		}
		// Padding happened to be valid; the decrypted bytes must not parse as a token.
		var tok oauth2.Token
		assert.Error(t, json.Unmarshal([]byte(plain), &tok),
			"wrong-key garbage that passes unpad must not be valid JSON")
	})
}

// ---------------------------------------------------------------------------
// TestReEncryptUserToken
// ---------------------------------------------------------------------------

func TestReEncryptUserToken_HappyPath(t *testing.T) {
	api := &plugintest.API{}
	p := makeReencryptPlugin(t, api)
	mockCommonLogCalls(api)

	tokenBytes := encryptedTokenWithKey(t, testOldEncryptionKey)
	kvKey := testUserID + GitlabUserTokenKey

	api.On("KVGet", kvKey).Return(tokenBytes, nil).Once()
	var storedBytes []byte
	api.On("KVCompareAndSet", kvKey, tokenBytes, isNonNilBytes).
		Run(func(args mock.Arguments) {
			storedBytes = args.Get(2).([]byte)
		}).
		Return(true, nil).Once()

	migrated, err := p.reEncryptUserToken(kvKey, testNewEncryptionKey, testOldEncryptionKey)
	require.NoError(t, err)
	assert.True(t, migrated)

	// Verify the stored ciphertext can be decrypted with the new key and yields the original token.
	require.NotNil(t, storedBytes)
	decrypted, decErr := decrypt([]byte(testNewEncryptionKey), string(storedBytes))
	require.NoError(t, decErr)
	var tok oauth2.Token
	require.NoError(t, json.Unmarshal([]byte(decrypted), &tok))
	assert.Equal(t, "test-access-token", tok.AccessToken)

	api.AssertExpectations(t)
}

func TestReEncryptUserToken_AlreadyMigrated(t *testing.T) {
	api := &plugintest.API{}
	p := makeReencryptPlugin(t, api)

	// Token already encrypted with the new key.
	tokenBytes := encryptedTokenWithKey(t, testNewEncryptionKey)
	kvKey := testUserID + GitlabUserTokenKey

	api.On("KVGet", kvKey).Return(tokenBytes, nil).Once()

	migrated, err := p.reEncryptUserToken(kvKey, testNewEncryptionKey, testOldEncryptionKey)
	require.NoError(t, err)
	assert.False(t, migrated, "should report not migrated when token is already using the new key")

	api.AssertNotCalled(t, "KVCompareAndSet", kvKey, mock.Anything, mock.Anything)
	api.AssertExpectations(t)
}

func TestReEncryptUserToken_NilToken(t *testing.T) {
	api := &plugintest.API{}
	p := makeReencryptPlugin(t, api)

	kvKey := testUserID + GitlabUserTokenKey
	api.On("KVGet", kvKey).Return(nil, nil).Once()

	migrated, err := p.reEncryptUserToken(kvKey, testNewEncryptionKey, testOldEncryptionKey)
	require.NoError(t, err)
	assert.False(t, migrated)
	api.AssertExpectations(t)
}

func TestReEncryptUserToken_DecryptFailure(t *testing.T) {
	api := &plugintest.API{}
	p := makeReencryptPlugin(t, api)
	mockCommonLogCalls(api)

	kvKey := testUserID + GitlabUserTokenKey
	// Random garbage that can't be decrypted by either key.
	api.On("KVGet", kvKey).Return([]byte("bm90LXZhbGlkLWJhc2U2NA=="), nil).Once()

	mockForceDisconnectUser(t, api, testUserID)

	migrated, err := p.reEncryptUserToken(kvKey, testNewEncryptionKey, testOldEncryptionKey)
	assert.Error(t, err)
	assert.False(t, migrated)

	// Verify disconnect side-effects were triggered.
	api.AssertCalled(t, "PublishWebSocketEvent", WsEventDisconnect, mock.Anything, mock.Anything)
	api.AssertExpectations(t)
}

func TestReEncryptUserToken_StoreFailure(t *testing.T) {
	api := &plugintest.API{}
	p := makeReencryptPlugin(t, api)
	mockCommonLogCalls(api)

	tokenBytes := encryptedTokenWithKey(t, testOldEncryptionKey)
	kvKey := testUserID + GitlabUserTokenKey

	api.On("KVGet", kvKey).Return(tokenBytes, nil).Once()
	// Re-encrypt store fails.
	api.On("KVCompareAndSet", kvKey, tokenBytes, isNonNilBytes).
		Return(false, model.NewAppError("test", "test.store_error", nil, "kv store error", 500)).Once()

	mockForceDisconnectUser(t, api, testUserID)

	migrated, err := p.reEncryptUserToken(kvKey, testNewEncryptionKey, testOldEncryptionKey)
	assert.Error(t, err)
	assert.False(t, migrated)

	api.AssertCalled(t, "PublishWebSocketEvent", WsEventDisconnect, mock.Anything, mock.Anything)
	api.AssertExpectations(t)
}

func TestReEncryptUserToken_CASConflict(t *testing.T) {
	api := &plugintest.API{}
	p := makeReencryptPlugin(t, api)
	mockCommonLogCalls(api)

	tokenBytes := encryptedTokenWithKey(t, testOldEncryptionKey)
	kvKey := testUserID + GitlabUserTokenKey

	api.On("KVGet", kvKey).Return(tokenBytes, nil).Once()
	// CAS returns false with no error — the token was modified concurrently.
	api.On("KVCompareAndSet", kvKey, tokenBytes, isNonNilBytes).Return(false, nil).Once()

	migrated, err := p.reEncryptUserToken(kvKey, testNewEncryptionKey, testOldEncryptionKey)
	require.NoError(t, err)
	assert.False(t, migrated, "should skip user when token was modified concurrently")

	// Must NOT force-disconnect the user on a benign CAS conflict.
	api.AssertNotCalled(t, "PublishWebSocketEvent", mock.Anything, mock.Anything, mock.Anything)
	api.AssertExpectations(t)
}

// ---------------------------------------------------------------------------
// TestReEncryptUserData
// ---------------------------------------------------------------------------

func setupReEncryptUserDataPlugin(t *testing.T, api *plugintest.API) *Plugin {
	t.Helper()
	p := makeReencryptPlugin(t, api)
	p.configuration.PreviousEncryptionKey = testOldEncryptionKey
	mockCommonLogCalls(api)
	// Cluster mutex lock/unlock: cluster.NewMutex prepends "mutex_" to the key.
	api.On("KVSetWithOptions", "mutex_gitlab-reencrypt-lock", isNonNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).
		Return(true, nil).Maybe()
	api.On("KVSetWithOptions", "mutex_gitlab-reencrypt-lock", isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).
		Return(true, nil).Maybe()
	// Audit logging.
	api.On("LogAuditRec", mock.Anything).Maybe()
	return p
}

func TestReEncryptUserData_NoUsers(t *testing.T) {
	api := &plugintest.API{}
	p := setupReEncryptUserDataPlugin(t, api)

	api.On("KVList", 0, 1000).Return([]string{}, nil).Once()

	p.reEncryptUserData(testNewEncryptionKey, testOldEncryptionKey)

	api.AssertExpectations(t)
}

func TestReEncryptUserData_HappyPath(t *testing.T) {
	api := &plugintest.API{}
	p := setupReEncryptUserDataPlugin(t, api)

	user1Key := "user1" + GitlabUserTokenKey
	user2Key := "user2" + GitlabUserTokenKey

	api.On("KVList", 0, 1000).Return([]string{user1Key, user2Key}, nil).Once()

	token1Bytes := encryptedTokenWithKey(t, testOldEncryptionKey)
	token2Bytes := encryptedTokenWithKey(t, testOldEncryptionKey)

	api.On("KVGet", user1Key).Return(token1Bytes, nil).Once()
	api.On("KVGet", user2Key).Return(token2Bytes, nil).Once()

	api.On("KVCompareAndSet", user1Key, token1Bytes, isNonNilBytes).Return(true, nil).Once()
	api.On("KVCompareAndSet", user2Key, token2Bytes, isNonNilBytes).Return(true, nil).Once()

	p.reEncryptUserData(testNewEncryptionKey, testOldEncryptionKey)

	api.AssertExpectations(t)
}

func TestReEncryptUserData_MultiplePages(t *testing.T) {
	api := &plugintest.API{}
	p := setupReEncryptUserDataPlugin(t, api)

	page0Keys := make([]string, 1000)
	for i := range page0Keys {
		page0Keys[i] = fmt.Sprintf("user%d%s", i, GitlabUserTokenKey)
	}
	api.On("KVList", 0, 1000).Return(page0Keys, nil).Once()
	api.On("KVList", 1, 1000).Return([]string{}, nil).Once()

	tokenBytes := encryptedTokenWithKey(t, testOldEncryptionKey)
	api.On("KVGet", mock.AnythingOfType("string")).Return(tokenBytes, nil).Maybe()
	casCount := 0
	api.On("KVCompareAndSet", mock.AnythingOfType("string"), tokenBytes, isNonNilBytes).
		Run(func(_ mock.Arguments) { casCount++ }).
		Return(true, nil).Maybe()

	p.reEncryptUserData(testNewEncryptionKey, testOldEncryptionKey)

	// Verify both pages were fetched.
	api.AssertCalled(t, "KVList", 0, 1000)
	api.AssertCalled(t, "KVList", 1, 1000)
	assert.Equal(t, len(page0Keys), casCount, "all page-0 keys should have been re-encrypted")
}

func TestReEncryptUserData_ListKeysError(t *testing.T) {
	api := &plugintest.API{}
	p := setupReEncryptUserDataPlugin(t, api)

	api.On("KVList", 0, 1000).Return(nil, model.NewAppError("test", "test.list_error", nil, "kv list error", 500)).Once()

	p.reEncryptUserData(testNewEncryptionKey, testOldEncryptionKey)

	// No token operations should be attempted when the key list fails.
	api.AssertNotCalled(t, "KVGet", testUserID+GitlabUserTokenKey)
	api.AssertExpectations(t)
}

func TestReEncryptUserData_PageErrorAfterFirstPage(t *testing.T) {
	api := &plugintest.API{}
	p := setupReEncryptUserDataPlugin(t, api)

	page0Keys := make([]string, 1000)
	for i := range page0Keys {
		page0Keys[i] = fmt.Sprintf("user%d%s", i, GitlabUserTokenKey)
	}
	api.On("KVList", 0, 1000).Return(page0Keys, nil).Once()
	api.On("KVList", 1, 1000).Return(nil, model.NewAppError("test", "test.list_error", nil, "page 1 error", 500)).Once()

	tokenBytes := encryptedTokenWithKey(t, testOldEncryptionKey)
	api.On("KVGet", mock.AnythingOfType("string")).Return(tokenBytes, nil).Maybe()
	casCount := 0
	api.On("KVCompareAndSet", mock.AnythingOfType("string"), tokenBytes, isNonNilBytes).
		Run(func(_ mock.Arguments) { casCount++ }).
		Return(true, nil).Maybe()

	p.reEncryptUserData(testNewEncryptionKey, testOldEncryptionKey)

	// Verify page 0 was fetched and page 1 was attempted.
	api.AssertCalled(t, "KVList", 0, 1000)
	api.AssertCalled(t, "KVList", 1, 1000)
	assert.Equal(t, len(page0Keys), casCount, "all page-0 keys should have been re-encrypted despite page-1 error")
}

func TestReEncryptUserData_DecryptFailureContinuesOtherUsers(t *testing.T) {
	api := &plugintest.API{}
	p := setupReEncryptUserDataPlugin(t, api)

	user1Key := "user1" + GitlabUserTokenKey
	user2Key := "user2" + GitlabUserTokenKey

	api.On("KVList", 0, 1000).Return([]string{user1Key, user2Key}, nil).Once()

	// user1: corrupted ciphertext triggers force disconnect.
	api.On("KVGet", user1Key).Return([]byte("bm90LXZhbGlkLWJhc2U2NA=="), nil).Once()
	mockForceDisconnectUser(t, api, "user1")

	// user2: succeeds.
	token2Bytes := encryptedTokenWithKey(t, testOldEncryptionKey)
	api.On("KVGet", user2Key).Return(token2Bytes, nil).Once()
	api.On("KVCompareAndSet", user2Key, token2Bytes, isNonNilBytes).Return(true, nil).Once()

	p.reEncryptUserData(testNewEncryptionKey, testOldEncryptionKey)

	api.AssertExpectations(t)
}

func TestReEncryptUserToken_InvalidJSON(t *testing.T) {
	api := &plugintest.API{}
	p := makeReencryptPlugin(t, api)
	mockCommonLogCalls(api)

	kvKey := testUserID + GitlabUserTokenKey

	// Encrypt non-JSON data with the old key — decrypt succeeds but JSON validation fails.
	notJSON := "this is not json"
	encrypted, err := encrypt([]byte(testOldEncryptionKey), notJSON)
	require.NoError(t, err)
	api.On("KVGet", kvKey).Return([]byte(encrypted), nil).Once()

	mockForceDisconnectUser(t, api, testUserID)

	migrated, reErr := p.reEncryptUserToken(kvKey, testNewEncryptionKey, testOldEncryptionKey)
	assert.Error(t, reErr)
	assert.False(t, migrated)

	api.AssertCalled(t, "PublishWebSocketEvent", WsEventDisconnect, mock.Anything, mock.Anything)
	api.AssertExpectations(t)
}

func TestReEncryptUserToken_KVGetError(t *testing.T) {
	api := &plugintest.API{}
	p := makeReencryptPlugin(t, api)
	mockCommonLogCalls(api)

	kvKey := testUserID + GitlabUserTokenKey
	api.On("KVGet", kvKey).Return(nil, model.NewAppError("test", "test.kv_error", nil, "kv error", 500)).Once()

	mockForceDisconnectUser(t, api, testUserID)

	migrated, err := p.reEncryptUserToken(kvKey, testNewEncryptionKey, testOldEncryptionKey)
	assert.Error(t, err)
	assert.False(t, migrated)

	api.AssertCalled(t, "PublishWebSocketEvent", WsEventDisconnect, mock.Anything, mock.Anything)
	api.AssertExpectations(t)
}

// ---------------------------------------------------------------------------
// TestGetGitlabUserTokenByMattermostID (fallback decryption)
// ---------------------------------------------------------------------------

func TestGetGitlabUserTokenByMattermostID_FallbackToPreviousKey(t *testing.T) {
	api := &plugintest.API{}
	p := makeReencryptPlugin(t, api)
	p.configuration.PreviousEncryptionKey = testOldEncryptionKey
	mockCommonLogCalls(api)

	kvKey := testUserID + GitlabUserTokenKey
	tokenBytes := encryptedTokenWithKey(t, testOldEncryptionKey)
	api.On("KVGet", kvKey).Return(tokenBytes, nil).Once()

	tok, apiErr := p.getGitlabUserTokenByMattermostID(testUserID)
	require.Nil(t, apiErr)
	require.NotNil(t, tok)
	assert.Equal(t, "test-access-token", tok.AccessToken)

	api.AssertExpectations(t)
}

func TestGetGitlabUserTokenByMattermostID_BothKeysFail(t *testing.T) {
	api := &plugintest.API{}
	p := makeReencryptPlugin(t, api)
	p.configuration.PreviousEncryptionKey = testOldEncryptionKey

	kvKey := testUserID + GitlabUserTokenKey
	// Garbage that neither key can decrypt.
	api.On("KVGet", kvKey).Return([]byte("bm90LXZhbGlkLWJhc2U2NA=="), nil).Once()
	api.On("LogWarn", "Unable to decrypt GitLab access token", "user_id", testUserID).Once()

	tok, apiErr := p.getGitlabUserTokenByMattermostID(testUserID)
	require.NotNil(t, apiErr)
	assert.Nil(t, tok)
	assert.Equal(t, "Unable to decrypt access token.", apiErr.Message)

	api.AssertExpectations(t)
}

// ---------------------------------------------------------------------------
// TestForceDisconnectUser
// ---------------------------------------------------------------------------

func TestForceDisconnectUser_HappyPath(t *testing.T) {
	api := &plugintest.API{}
	p := makeReencryptPlugin(t, api)
	mockCommonLogCalls(api)

	infoKey := testUserID + GitlabUserInfoKey
	api.On("KVGet", infoKey).Return(marshaledUserInfo(t), nil).Once()

	api.On("KVSetWithOptions", testUserID+GitlabUserTokenKey, isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("KVSetWithOptions", testUserID+GitlabUserInfoKey, isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("KVCompareAndDelete", testGitlabUsername+GitlabUsernameKey, []byte(testUserID)).Return(true, nil).Once()
	api.On("KVSetWithOptions", fmt.Sprintf("%d%s", testGitlabUserID, GitlabIDUsernameKey), isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("GetUser", testUserID).Return(&model.User{Props: model.StringMap{"git_user": testGitlabUsername}}, nil).Once()
	api.On("UpdateUser", mock.Anything).Return(&model.User{}, nil).Once()
	api.On("PublishWebSocketEvent", WsEventDisconnect, mock.Anything, mock.Anything).Return(nil).Once()
	api.On("GetDirectChannel", testUserID, "bot-user-id").Return(&model.Channel{Id: "dm-ch"}, nil).Once()
	api.On("CreatePost", mock.Anything).Return(&model.Post{}, nil).Once()

	p.forceDisconnectUser(testUserID)

	api.AssertExpectations(t)
}

func TestForceDisconnectUser_UserInfoNotFound(t *testing.T) {
	api := &plugintest.API{}
	p := makeReencryptPlugin(t, api)
	mockCommonLogCalls(api)

	// User info missing — partial cleanup using only userID.
	infoKey := testUserID + GitlabUserInfoKey
	api.On("KVGet", infoKey).Return(nil, nil).Once()
	// getGitlabUserInfoByMattermostID falls back to the migration key when _userinfo is nil.
	api.On("KVGet", testUserID+GitlabMigrationTokenKey).Return(nil, nil).Once()

	api.On("KVSetWithOptions", testUserID+GitlabUserTokenKey, isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("KVSetWithOptions", testUserID+GitlabUserInfoKey, isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	// No username/ID mapping deletes since userInfo is nil (GitlabUsername="" and GitlabUserID=0).
	api.On("GetUser", testUserID).Return(&model.User{Props: model.StringMap{}}, nil).Once()
	api.On("PublishWebSocketEvent", WsEventDisconnect, mock.Anything, mock.Anything).Return(nil).Once()
	api.On("GetDirectChannel", testUserID, "bot-user-id").Return(&model.Channel{Id: "dm-ch"}, nil).Once()
	api.On("CreatePost", mock.Anything).Return(&model.Post{}, nil).Once()

	p.forceDisconnectUser(testUserID)

	// Mapping deletes must NOT be called when we have no GitLab identity info.
	api.AssertNotCalled(t, "KVCompareAndDelete", testGitlabUsername+GitlabUsernameKey, mock.Anything)
	api.AssertExpectations(t)
}

func TestForceDisconnectUser_DMFailure(t *testing.T) {
	api := &plugintest.API{}
	p := makeReencryptPlugin(t, api)
	mockCommonLogCalls(api)

	infoKey := testUserID + GitlabUserInfoKey
	api.On("KVGet", infoKey).Return(marshaledUserInfo(t), nil).Once()
	api.On("KVSetWithOptions", testUserID+GitlabUserTokenKey, isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("KVSetWithOptions", testUserID+GitlabUserInfoKey, isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("KVCompareAndDelete", testGitlabUsername+GitlabUsernameKey, []byte(testUserID)).Return(true, nil).Once()
	api.On("KVSetWithOptions", fmt.Sprintf("%d%s", testGitlabUserID, GitlabIDUsernameKey), isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("GetUser", testUserID).Return(&model.User{Props: model.StringMap{}}, nil).Once()
	api.On("PublishWebSocketEvent", WsEventDisconnect, mock.Anything, mock.Anything).Return(nil).Once()

	// DM channel lookup fails — must be handled gracefully without panicking.
	api.On("GetDirectChannel", testUserID, "bot-user-id").Return(nil, &model.AppError{Message: "channel not found"}).Once()

	p.forceDisconnectUser(testUserID)

	api.AssertExpectations(t)
}

// ---------------------------------------------------------------------------
// TestDisconnectGitlabAccount_FallbackWhenUserInfoMissing
// ---------------------------------------------------------------------------

func TestDisconnectGitlabAccount_FallbackWhenUserInfoMissing(t *testing.T) {
	api := &plugintest.API{}
	p := makeReencryptPlugin(t, api)
	mockCommonLogCalls(api)

	api.On("KVGet", testUserID+GitlabUserInfoKey).Return(nil, nil).Once()
	api.On("KVGet", testUserID+GitlabMigrationTokenKey).Return(nil, nil).Once()

	api.On("KVSetWithOptions", "mutex_"+testUserID+ConnectMutexKey, isNonNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("KVSetWithOptions", "mutex_"+testUserID+ConnectMutexKey, isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()

	api.On("KVSetWithOptions", testUserID+GitlabMigrationTokenKey, isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("KVSetWithOptions", testUserID+GitlabUserTokenKey, isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("KVSetWithOptions", testUserID+GitlabUserInfoKey, isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("GetUser", testUserID).Return(&model.User{Props: model.StringMap{"git_user": "someUser"}}, nil).Once()
	api.On("UpdateUser", mock.Anything).Return(&model.User{}, nil).Once()
	api.On("PublishWebSocketEvent", WsEventDisconnect, mock.Anything, mock.Anything).Return(nil).Once()

	require.NoError(t, p.disconnectGitlabAccount(testUserID))

	// The websocket disconnect event must still be published despite user info being missing.
	api.AssertCalled(t, "PublishWebSocketEvent", WsEventDisconnect, mock.Anything, mock.Anything)
	api.AssertExpectations(t)
}

func TestDisconnectGitlabAccount_OnlyRemovesOwnedUsernameMapping(t *testing.T) {
	api := &plugintest.API{}
	p := makeReencryptPlugin(t, api)
	mockCommonLogCalls(api)

	mutexKey := "mutex_" + testUserID + ConnectMutexKey
	api.On("KVSetWithOptions", mutexKey, isNonNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("KVSetWithOptions", mutexKey, isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()

	api.On("KVGet", testUserID+GitlabUserInfoKey).Return(marshaledUserInfo(t), nil).Once()
	api.On("KVSetWithOptions", testUserID+GitlabUserInfoKey, isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("KVSetWithOptions", testUserID+GitlabUserTokenKey, isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("KVSetWithOptions", testUserID+GitlabMigrationTokenKey, isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	// The username now belongs to another user, so the compare-and-delete does not match.
	api.On("KVCompareAndDelete", testGitlabUsername+GitlabUsernameKey, []byte(testUserID)).Return(false, nil).Once()
	api.On("KVSetWithOptions", fmt.Sprintf("%d%s", testGitlabUserID, GitlabIDUsernameKey), isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("GetUser", testUserID).Return(&model.User{Props: model.StringMap{}}, nil).Once()
	api.On("PublishWebSocketEvent", WsEventDisconnect, mock.Anything, mock.Anything).Return(nil).Once()

	require.NoError(t, p.disconnectGitlabAccount(testUserID))

	api.AssertNotCalled(t, "KVSetWithOptions", testGitlabUsername+GitlabUsernameKey, mock.Anything, mock.Anything)
	api.AssertExpectations(t)
}

func marshaledLegacyUserInfo(t *testing.T, encryptionKey string) []byte {
	t.Helper()
	legacyAccessToken, err := encrypt([]byte(encryptionKey), "legacy-access-token")
	require.NoError(t, err)
	legacyInfo := struct {
		gitlab.UserInfo
		Token *oauth2.Token
	}{
		UserInfo: gitlab.UserInfo{
			UserID:         testUserID,
			GitlabUsername: testGitlabUsername,
			GitlabUserID:   testGitlabUserID,
		},
		Token: &oauth2.Token{AccessToken: legacyAccessToken, TokenType: "Bearer"},
	}
	b, err := json.Marshal(legacyInfo)
	require.NoError(t, err)
	return b
}

func TestMigrateGitlabToken_FallsBackToPreviousKey(t *testing.T) {
	api := &plugintest.API{}
	p := makeReencryptPlugin(t, api)
	p.configuration.PreviousEncryptionKey = testOldEncryptionKey
	mockCommonLogCalls(api)

	mutexKey := "mutex_" + testUserID + TokenMutexKey
	api.On("KVSetWithOptions", mutexKey, isNonNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("KVSetWithOptions", mutexKey, isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("KVGet", testUserID+GitlabMigrationTokenKey).Return(marshaledLegacyUserInfo(t, testOldEncryptionKey), nil).Once()
	api.On("KVSetWithOptions", testUserID+GitlabUserInfoKey, isNonNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("KVSetWithOptions", testUserID+GitlabUserTokenKey, isNonNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("KVSetWithOptions", testUserID+GitlabMigrationTokenKey, isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()

	tok, apiErr := p.migrateGitlabToken(testUserID)
	require.Nil(t, apiErr)
	require.NotNil(t, tok)
	assert.Equal(t, "legacy-access-token", tok.AccessToken)

	api.AssertExpectations(t)
}

func TestDisconnectGitlabAccountDeletesLegacyToken(t *testing.T) {
	api := &plugintest.API{}
	p := makeReencryptPlugin(t, api)
	mockCommonLogCalls(api)

	mutexKey := "mutex_" + testUserID + ConnectMutexKey
	api.On("KVSetWithOptions", mutexKey, isNonNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("KVSetWithOptions", mutexKey, isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()

	api.On("KVGet", testUserID+GitlabUserInfoKey).Return(nil, nil).Once()
	api.On("KVGet", testUserID+GitlabMigrationTokenKey).Return(marshaledLegacyUserInfo(t, testOldEncryptionKey), nil).Once()
	api.On("KVSetWithOptions", testUserID+GitlabUserInfoKey, isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("KVSetWithOptions", testUserID+GitlabUserTokenKey, isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("KVSetWithOptions", testUserID+GitlabMigrationTokenKey, isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("KVCompareAndDelete", testGitlabUsername+GitlabUsernameKey, []byte(testUserID)).Return(true, nil).Once()
	api.On("KVSetWithOptions", fmt.Sprintf("%d%s", testGitlabUserID, GitlabIDUsernameKey), isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
	api.On("GetUser", testUserID).Return(&model.User{Props: model.StringMap{}}, nil).Once()
	api.On("PublishWebSocketEvent", WsEventDisconnect, mock.Anything, mock.Anything).Return(nil).Once()

	require.NoError(t, p.disconnectGitlabAccount(testUserID))

	api.AssertExpectations(t)
}

func TestGetOrRefreshToken_PreservesUnreadableConnection(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy=%t", legacy), func(t *testing.T) {
			api := &plugintest.API{}
			p := makeReencryptPlugin(t, api)
			mockCommonLogCalls(api)
			tokenKey := testUserID + GitlabUserTokenKey
			if legacy {
				api.On("KVGet", tokenKey).Return(nil, nil).Once()
				mutexKey := "mutex_" + testUserID + TokenMutexKey
				api.On("KVSetWithOptions", mutexKey, isNonNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
				api.On("KVSetWithOptions", mutexKey, isNilBytes, mock.AnythingOfType("model.PluginKVSetOptions")).Return(true, nil).Once()
				api.On("KVGet", testUserID+GitlabMigrationTokenKey).Return(marshaledLegacyUserInfo(t, testOldEncryptionKey), nil).Once()
			} else {
				api.On("KVGet", tokenKey).Return(encryptedTokenWithKey(t, testOldEncryptionKey), nil).Once()
			}
			tok, err := p.getOrRefreshToken(&gitlab.UserInfo{UserID: testUserID}, true)
			require.Nil(t, tok)
			var apiErr *APIErrorResponse
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, APIErrorIDNotConnected, apiErr.ID)
			assert.Contains(t, apiErr.Message, "/gitlab disconnect")
			api.AssertExpectations(t)
		})
	}
}

func TestGetOrRefreshToken_KVFailureSkipsMigration(t *testing.T) {
	api := &plugintest.API{}
	p := makeReencryptPlugin(t, api)
	api.On("KVGet", testUserID+GitlabUserTokenKey).Return(nil, model.NewAppError("test", "test.kv_error", nil, "kv error", 500)).Once()
	tok, err := p.getOrRefreshToken(&gitlab.UserInfo{UserID: testUserID}, true)
	require.Nil(t, tok)
	var apiErr *APIErrorResponse
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, APIErrorIDKVError, apiErr.ID)
	api.AssertExpectations(t)
}

func TestHandleRevokedTokenKeepsUnreadableConnection(t *testing.T) {
	p, api, info, token := setupRevokedTokenTest(t)
	p.configuration.EncryptionKey = testOldEncryptionKey
	mockCommonLogCalls(api)

	p.handleRevokedToken(info, token, true)

	api.AssertNotCalled(t, "KVSetWithOptions", info.UserID+GitlabUserTokenKey, []byte(nil), mock.Anything)
	api.AssertNotCalled(t, "KVSetWithOptions", info.UserID+GitlabUserInfoKey, []byte(nil), mock.Anything)
	api.AssertNotCalled(t, "CreatePost", mock.Anything)
}

func TestDecryptRejectsEmptyToken(t *testing.T) {
	_, err := decrypt([]byte(testNewEncryptionKey), "")
	require.Error(t, err)
}

func TestDisconnectKeepsIdentityOnStorageFailure(t *testing.T) {
	for _, readFailure := range []bool{false, true} {
		t.Run(fmt.Sprintf("read=%t", readFailure), func(t *testing.T) {
			api := &plugintest.API{}
			p := makeReencryptPlugin(t, api)
			mockCommonLogCalls(api)
			failure := model.NewAppError("test", "test.kv_error", nil, "kv error", 500)
			api.On("KVGet", testUserID+GitlabUserInfoKey).Return(nil, nil).Once()
			if readFailure {
				api.On("KVGet", testUserID+GitlabMigrationTokenKey).Return(nil, failure).Once()
			} else {
				api.On("KVGet", testUserID+GitlabMigrationTokenKey).Return(marshaledLegacyUserInfo(t, testOldEncryptionKey), nil).Once()
				api.On("KVCompareAndDelete", testGitlabUsername+GitlabUsernameKey, []byte(testUserID)).Return(true, nil).Once()
				api.On("KVSetWithOptions", fmt.Sprintf("%d%s", testGitlabUserID, GitlabIDUsernameKey), isNilBytes, mock.Anything).Return(true, nil).Once()
				api.On("KVSetWithOptions", testUserID+GitlabMigrationTokenKey, isNilBytes, mock.Anything).Return(false, failure).Once()
			}
			require.Error(t, p.disconnectGitlabAccountLocked(testUserID))
			api.AssertNotCalled(t, "PublishWebSocketEvent", WsEventDisconnect, mock.Anything, mock.Anything)
			api.AssertExpectations(t)
		})
	}
}

func TestDisconnectCommandWithoutIdentity(t *testing.T) {
	p, msg, api := setupInstanceCommandTest(t, []string{"production"}, map[string]InstanceConfiguration{
		"production": {GitlabURL: "https://gitlab.example.com", GitlabOAuthClientID: "client-id", GitlabOAuthClientSecret: "client-secret"},
	})
	p.configuration.DefaultInstanceName = "production"
	api.On("KVGet", testUserID+GitlabUserInfoKey).Return([]byte("{"), nil).Once()
	api.On("KVGet", testUserID+GitlabMigrationTokenKey).Return(nil, nil).Once()
	api.On("GetUser", testUserID).Return(&model.User{}, nil).Once()
	api.On("PublishWebSocketEvent", WsEventDisconnect, mock.Anything, mock.Anything).Return(nil).Once()
	_, err := p.ExecuteCommand(nil, &model.CommandArgs{Command: "/gitlab disconnect", UserId: testUserID, ChannelId: "channel_id"})
	require.Nil(t, err)
	require.Contains(t, *msg, "Your GitLab account is disconnected.")
	api.AssertCalled(t, "KVSetWithOptions", testUserID+GitlabUserTokenKey, isNilBytes, mock.Anything)
}

func TestDisconnectCommandNeverConnected(t *testing.T) {
	p, msg, api := setupInstanceCommandTest(t, []string{"production"}, map[string]InstanceConfiguration{
		"production": {GitlabURL: "https://gitlab.example.com", GitlabOAuthClientID: "client-id", GitlabOAuthClientSecret: "client-secret"},
	})
	p.configuration.DefaultInstanceName = "production"
	api.On("KVGet", testUserID+GitlabUserInfoKey).Return(nil, nil).Once()
	api.On("KVGet", testUserID+GitlabMigrationTokenKey).Return(nil, nil).Once()
	api.On("GetUser", testUserID).Return(&model.User{}, nil).Once()
	api.On("PublishWebSocketEvent", WsEventDisconnect, mock.Anything, mock.Anything).Return(nil).Once()
	_, err := p.ExecuteCommand(nil, &model.CommandArgs{Command: "/gitlab disconnect", UserId: testUserID, ChannelId: "channel_id"})
	require.Nil(t, err)
	require.Contains(t, *msg, "Your GitLab account is disconnected.")
	require.Contains(t, *msg, "`/gitlab connect`")
}

func TestDeactivationRemovesCredentialsForDeletedUser(t *testing.T) {
	api := &plugintest.API{}
	p := makeReencryptPlugin(t, api)
	mockCommonLogCalls(api)
	key := "mutex_" + testUserID + ConnectMutexKey
	api.On("KVSetWithOptions", key, isNonNilBytes, mock.Anything).Return(true, nil).Once()
	api.On("KVSetWithOptions", key, isNilBytes, mock.Anything).Return(true, nil).Once()
	notFound := model.NewAppError("test", "app.user.get.app_error", nil, "user deleted", 404)
	api.On("GetUser", testUserID).Return(nil, notFound).Twice()
	api.On("KVGet", testUserID+GitlabUserInfoKey).Return(marshaledUserInfo(t), nil).Once()
	api.On("KVCompareAndDelete", testGitlabUsername+GitlabUsernameKey, []byte(testUserID)).Return(true, nil).Once()
	api.On("KVSetWithOptions", fmt.Sprintf("%d%s", testGitlabUserID, GitlabIDUsernameKey), isNilBytes, mock.Anything).Return(true, nil).Once()
	for _, suffix := range []string{GitlabUserInfoKey, GitlabMigrationTokenKey, GitlabUserTokenKey} {
		api.On("KVSetWithOptions", testUserID+suffix, isNilBytes, mock.Anything).Return(true, nil).Once()
	}
	api.On("PublishWebSocketEvent", WsEventDisconnect, mock.Anything, mock.Anything).Return(nil).Once()

	require.NoError(t, p.disconnectDeactivatedUser(context.Background(), testUserID))
	api.AssertNotCalled(t, "UpdateUser", mock.Anything)
	api.AssertExpectations(t)
}

func TestDeactivationRetryChecksForReactivation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := &plugintest.API{}
		p := makeReencryptPlugin(t, api)
		mockCommonLogCalls(api)
		key := "mutex_" + testUserID + ConnectMutexKey
		api.On("KVSetWithOptions", key, isNonNilBytes, mock.Anything).Return(true, nil).Twice()
		api.On("KVSetWithOptions", key, isNilBytes, mock.Anything).Return(true, nil).Twice()
		api.On("GetUser", testUserID).Return(nil, model.NewAppError("test", "test.kv_error", nil, "unavailable", 500)).Once()
		api.On("GetUser", testUserID).Return(&model.User{Id: testUserID}, nil).Once()
		p.retryDeactivation(context.Background(), testUserID)
		api.AssertExpectations(t)
	})
}

func TestDeactivationRetryRemovesCredentials(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := &plugintest.API{}
		p := makeReencryptPlugin(t, api)
		mockCommonLogCalls(api)
		p.cleanupCtx, p.stopCleanup = context.WithCancel(context.Background())
		defer p.stopCleanup()
		key := "mutex_" + testUserID + ConnectMutexKey
		api.On("KVSetWithOptions", key, isNonNilBytes, mock.Anything).Return(true, nil).Twice()
		api.On("KVSetWithOptions", key, isNilBytes, mock.Anything).Return(true, nil).Twice()
		user := &model.User{Id: testUserID, DeleteAt: 1}
		api.On("GetUser", testUserID).Return(user, nil).Times(3)
		api.On("KVGet", testUserID+GitlabUserInfoKey).Return(nil, model.NewAppError("test", "kv", nil, "failure", 500)).Once()
		api.On("KVGet", testUserID+GitlabUserInfoKey).Return(nil, nil).Once()
		api.On("KVGet", testUserID+GitlabMigrationTokenKey).Return(nil, nil).Once()
		for _, suffix := range []string{GitlabUserInfoKey, GitlabMigrationTokenKey, GitlabUserTokenKey} {
			api.On("KVSetWithOptions", testUserID+suffix, isNilBytes, mock.Anything).Return(true, nil).Once()
		}
		api.On("PublishWebSocketEvent", WsEventDisconnect, mock.Anything, mock.Anything).Return(nil).Once()
		p.UserHasBeenDeactivated(nil, user)
		time.Sleep(2 * time.Second)
		synctest.Wait()
		api.AssertExpectations(t)
	})
}

func TestShutdownWaitsForDeactivationRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := &plugintest.API{}
		p := makeReencryptPlugin(t, api)
		mockCommonLogCalls(api)
		p.cleanupCtx, p.stopCleanup = context.WithCancel(context.Background())
		key := "mutex_" + testUserID + ConnectMutexKey
		locked := make(chan struct{})
		release := make(chan struct{})
		api.On("KVSetWithOptions", key, isNonNilBytes, mock.Anything).Return(true, nil).Once()
		api.On("KVSetWithOptions", key, isNonNilBytes, mock.Anything).Run(func(mock.Arguments) {
			close(locked)
			<-release
		}).Return(true, nil).Once()
		api.On("KVSetWithOptions", key, isNilBytes, mock.Anything).Return(true, nil).Twice()
		api.On("GetUser", testUserID).Return(nil, model.NewAppError("test", "test.kv_error", nil, "unavailable", 500)).Once()
		user := &model.User{Id: testUserID, DeleteAt: 1}
		p.UserHasBeenDeactivated(nil, user)
		<-locked
		done := make(chan struct{})
		go func() {
			p.shutdownCleanup()
			close(done)
		}()
		<-p.cleanupCtx.Done()
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("shutdown returned while the retry was acquiring the lock")
		default:
		}
		close(release)
		<-done
		p.UserHasBeenDeactivated(nil, user)
		api.AssertExpectations(t)
	})
}
