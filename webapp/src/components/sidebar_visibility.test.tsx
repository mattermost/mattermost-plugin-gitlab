// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import '@testing-library/jest-dom';

import React from 'react';
import {Provider} from 'react-redux';
import {createStore} from 'redux';
import {render, screen} from '@testing-library/react';

import {pluginStateKey} from 'src/types/store';

import ActionTypes from '../action_types';
import pluginReducer from '../reducers';

import SidebarHeader from './sidebar_header';
import TeamSidebar from './team_sidebar';

jest.mock('./sidebar_buttons', () => ({
    __esModule: true,
    default: () => <div data-testid='sidebar-buttons'/>,
}));

function renderWithPluginState(component: React.ReactElement, enableLeftSidebar: boolean, teamCount: number) {
    const myMembers: Record<string, Record<string, never>> = {};
    for (let i = 0; i < teamCount; i++) {
        myMembers[`team-${i}`] = {};
    }

    const pluginStore = createStore(pluginReducer);
    pluginStore.dispatch({
        type: ActionTypes.RECEIVED_CONNECTED,
        data: {
            connected: true,
            left_sidebar_enabled: enableLeftSidebar,
            gitlab_url: '',
            organization: '',
            gitlab_username: '',
            gitlab_client_id: '',
            settings: {
                sidebar_buttons: 'team',
                daily_reminder: true,
                notifications: true,
            },
        },
    });
    const pluginState = pluginStore.getState();
    const state = {
        entities: {
            teams: {
                myMembers,
            },
        },
        [pluginStateKey]: pluginState,
    };
    const store = createStore((currentState: typeof state = state) => currentState, state);

    return render(<Provider store={store}>{component}</Provider>);
}

describe('left sidebar visibility', () => {
    test('shows the sidebar header buttons when the setting is enabled', () => {
        renderWithPluginState(<SidebarHeader theme={{}}/>, true, 1);

        expect(screen.getByTestId('sidebar-buttons')).toBeInTheDocument();
    });

    test('hides the sidebar header buttons when the setting is disabled', () => {
        renderWithPluginState(<SidebarHeader theme={{}}/>, false, 1);

        expect(screen.queryByTestId('sidebar-buttons')).not.toBeInTheDocument();
    });

    test('shows the team sidebar buttons when the setting is enabled', () => {
        renderWithPluginState(<TeamSidebar theme={{}}/>, true, 2);

        expect(screen.getByTestId('sidebar-buttons')).toBeInTheDocument();
    });

    test('hides the team sidebar buttons when the setting is disabled', () => {
        renderWithPluginState(<TeamSidebar theme={{}}/>, false, 2);

        expect(screen.queryByTestId('sidebar-buttons')).not.toBeInTheDocument();
    });
});
