// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import {describe, expect, it} from '@jest/globals';

import {UserProfile} from '@mattermost/types/users';

import {displayUsernameForUser, getErrorMessage} from './user_utils';

describe('getErrorMessage', () => {
    it('should return the message field of a JSON error string', () => {
        expect(getErrorMessage('{"message": "something went wrong"}')).toBe('something went wrong');
    });

    it('should return the input unchanged when it is not JSON', () => {
        expect(getErrorMessage('plain error text')).toBe('plain error text');
    });

    it.each(['{}', '123', 'null', '{"message": 5}'])('should return the input unchanged when the JSON has no string message: %s', (input) => {
        expect(getErrorMessage(input)).toBe(input);
    });
});

describe('displayUsernameForUser', () => {
    const user = {
        username: 'jdoe',
        nickname: 'Johnny',
        first_name: 'John',
        last_name: 'Doe',
    } as UserProfile;

    it('should return an empty string when there is no user', () => {
        expect(displayUsernameForUser(null, {})).toBe('');
    });

    it('should return the username by default', () => {
        expect(displayUsernameForUser(user, {TeammateNameDisplay: 'username'})).toBe('jdoe');
    });

    it('should return the nickname for nickname_full_name', () => {
        expect(displayUsernameForUser(user, {TeammateNameDisplay: 'nickname_full_name'})).toBe('Johnny');
    });

    it('should fall back to the full name when there is no nickname', () => {
        expect(displayUsernameForUser({...user, nickname: ''}, {TeammateNameDisplay: 'nickname_full_name'})).toBe('John Doe');
    });

    it('should return the full name for full_name', () => {
        expect(displayUsernameForUser(user, {TeammateNameDisplay: 'full_name'})).toBe('John Doe');
    });
});
