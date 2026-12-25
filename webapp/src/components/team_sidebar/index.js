// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import {connect} from 'react-redux';

import {getEnableLeftSidebar} from 'src/selectors';

import TeamSidebar from './team_sidebar.jsx';

function mapStateToProps(state) {
    const members = state.entities.teams.myMembers || {};
    return {
        show: getEnableLeftSidebar(state) && Object.keys(members).length > 1,
    };
}

export default connect(mapStateToProps)(TeamSidebar);
