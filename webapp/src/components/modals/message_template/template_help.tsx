// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import React, {useState} from 'react';

const HELP_OPEN_KEY = 'gitlab_notify_help_open';
const HELP_REGION_ID = 'gitlab-notify-help';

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

    const toggle = () => {
        setOpen((current) => {
            storeOpen(!current);
            return !current;
        });
    };

    return (
        <div className='gitlab-template-help'>
            <div className='gitlab-template-help__notice'>
                <i
                    className='icon icon-information-outline gitlab-template-help__icon'
                    aria-hidden={true}
                />
                <div>
                    <div className='gitlab-template-help__title'>{'CI jobs post one of these messages by its title'}</div>
                    <button
                        type='button'
                        className='gitlab-template-help__toggle'
                        aria-expanded={open}
                        aria-controls={HELP_REGION_ID}
                        onClick={toggle}
                    >
                        {open ? 'Hide guide and example' : 'Show guide and example'}
                        <i
                            className={`icon ${open ? 'icon-chevron-up' : 'icon-chevron-down'}`}
                            aria-hidden={true}
                        />
                    </button>
                </div>
            </div>
            <div
                id={HELP_REGION_ID}
                className='gitlab-template-help__body'
                hidden={!open}
            >
                {open && <Markdown text={help}/>}
            </div>
        </div>
    );
}
