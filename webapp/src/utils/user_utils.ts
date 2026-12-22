// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import {ClientConfig} from '@mattermost/types/config';
import {UserProfile} from '@mattermost/types/users';
import {getFullName} from 'mattermost-redux/utils/user_utils';

export function displayUsernameForUser(user: UserProfile | null | undefined, config: Partial<ClientConfig>): string {
    if (user) {
        const nameFormat = config.TeammateNameDisplay;
        let name = user.username;
        if (nameFormat === 'nickname_full_name' && user.nickname && user.nickname !== '') {
            name = user.nickname;
        } else if ((user.first_name || user.last_name) && (nameFormat === 'nickname_full_name' || nameFormat === 'full_name')) {
            name = getFullName(user);
        }

        return name;
    }

    return '';
}

export function getErrorMessage(str: string): string {
    try {
        const parsed = JSON.parse(str);
        return typeof parsed?.message === 'string' ? parsed.message : str;
    } catch (e) {
        return str;
    }
}
