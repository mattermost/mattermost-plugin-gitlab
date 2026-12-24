// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import React, {useId, useState} from 'react';

import {Button} from '@mattermost/compass-ui/components/button';
import {Icon} from '@mattermost/compass-ui/components/icon';
import {SectionNotice} from '@mattermost/compass-ui/components/section-notice';
import {ChevronDownIcon, ChevronUpIcon} from '@mattermost/compass-icons/components';

const HELP_OPEN_KEY = 'gitlab_notify_help_open';

function readStoredOpen(): boolean {
    try {
        return window.localStorage.getItem(HELP_OPEN_KEY) === 'true';
    } catch {
        return false;
    }
}

function storeOpen(open: boolean) {
    try {
        window.localStorage.setItem(HELP_OPEN_KEY, String(open));
    } catch {
        // Storage can be unavailable (private mode); the toggle still works for this session.
    }
}

// Markdown renders through the host's post pipeline so code blocks and inline code match posts.
export function Markdown({text}: {text: string}) {
    const postUtils = window.PostUtils;
    if (!postUtils) {
        return <div className='gitlab-template-markdown gitlab-template-markdown--plain'>{text}</div>;
    }
    const html = postUtils.formatText(text, {atMentions: false, markdown: true});
    return (
        <div className='gitlab-template-markdown'>
            {postUtils.messageHtmlToComponent(html, false, {mentionHighlight: false})}
        </div>
    );
}

// NotifyHelp is a short notice with a disclosure for the full guide and example.
export function NotifyHelp({help}: {help: string}) {
    const [open, setOpen] = useState(readStoredOpen);
    const regionId = useId();

    const toggle = () => {
        setOpen((current) => {
            storeOpen(!current);
            return !current;
        });
    };

    return (
        <div className='gitlab-template-help'>
            <SectionNotice
                type='info'
                title='CI jobs post one of these messages by its title'
                description={
                    <Button
                        type='button'
                        emphasis='link'
                        size='small'
                        aria-expanded={open}
                        aria-controls={regionId}
                        trailingIcon={<Icon glyph={open ? <ChevronUpIcon/> : <ChevronDownIcon/>}/>}
                        onClick={toggle}
                    >
                        {open ? 'Hide guide and example' : 'Show guide and example'}
                    </Button>
                }
            />
            <div
                id={regionId}
                className='gitlab-template-help__body'
                hidden={!open}
            >
                {open && <Markdown text={help}/>}
            </div>
        </div>
    );
}
