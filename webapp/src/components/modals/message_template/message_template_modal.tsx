// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import React, {useEffect, useState} from 'react';
import {useDispatch, useSelector} from 'react-redux';
import {Modal} from 'react-bootstrap';

import {getMessageTemplateModal} from 'src/selectors';
import {closeMessageTemplateModal, saveMessageTemplate} from 'src/actions';
import {JobMessageDraft} from 'src/types';

const defaultTitle = 'Default';

type MessageRow = JobMessageDraft & {rowKey: string}

let nextRowKey = 0;
function newRowKey(): string {
    nextRowKey += 1;
    return `job-message-${nextRowKey}`;
}

function parseJobMessages(raw: string): MessageRow[] {
    if (!raw) {
        return [];
    }
    try {
        const parsed = JSON.parse(raw) as JobMessageDraft[];
        if (Array.isArray(parsed)) {
            return parsed.map((message) => ({
                rowKey: newRowKey(),
                title: message.title ?? '',
                template: message.template ?? '',
            }));
        }
    } catch {
        return [];
    }
    return [];
}

function withDefaultFirst(messages: MessageRow[], standard: string): MessageRow[] {
    let chosen: MessageRow = {rowKey: newRowKey(), title: defaultTitle, template: standard};
    let found = false;
    const rest: MessageRow[] = [];
    messages.forEach((message) => {
        if (message.title.trim() === defaultTitle && !found) {
            chosen = {...message, title: defaultTitle};
            found = true;
            return;
        }
        rest.push(message);
    });
    return [chosen, ...rest];
}

const MessageTemplateModal = () => {
    const dispatch = useDispatch();
    const modal = useSelector(getMessageTemplateModal);
    const multi = modal.feature === 'notify';
    const [template, setTemplate] = useState('');
    const [messages, setMessages] = useState<MessageRow[]>([]);
    const [open, setOpen] = useState<boolean[]>([]);
    const [helpOpen, setHelpOpen] = useState(false);
    const [error, setError] = useState('');
    const [saving, setSaving] = useState(false);

    useEffect(() => {
        const next = multi ? withDefaultFirst(parseJobMessages(modal.messages), modal.defaultTemplate) : [];
        setTemplate(modal.template ?? '');
        setMessages(next);
        setOpen(next.map((_, index) => index > 0));
        setHelpOpen(false);
        setError('');
        setSaving(false);
    }, [modal.template, modal.messages, modal.defaultTemplate, modal.path, modal.feature, modal.visible, multi]);

    if (!modal.visible) {
        return null;
    }

    const close = () => {
        dispatch(closeMessageTemplateModal());
    };

    const submit = async (clear: boolean) => {
        setSaving(true);
        setError('');
        const payloadMessages = multi ? withDefaultFirst(messages, modal.defaultTemplate) : [];
        if (multi && payloadMessages[0]) {
            payloadMessages[0] = {...payloadMessages[0], title: defaultTitle, template: modal.defaultTemplate};
        }
        const result = await saveMessageTemplate({
            channel_id: modal.channelId,
            path: modal.path,
            feature: modal.feature,
            template: clear || multi ? '' : template,
            messages: multi && !clear ? payloadMessages : [],
            clear,
        })();
        setSaving(false);
        if ('error' in result) {
            setError(result.error?.message || 'Could not save the template.');
            return;
        }
        close();
    };

    const updateMessage = (index: number, patch: Partial<JobMessageDraft>) => {
        setMessages((current) => current.map((message, messageIndex) => {
            if (messageIndex !== index) {
                return message;
            }
            return {...message, ...patch};
        }));
    };

    const toggle = (index: number) => {
        setOpen((current) => current.map((isOpen, messageIndex) => (messageIndex === index ? !isOpen : isOpen)));
    };

    return (
        <Modal
            dialogClassName='modal--scroll'
            show={true}
            onHide={close}
            size='lg'
            backdrop='static'
        >
            <Modal.Header closeButton={true}>
                <Modal.Title>
                    {multi ? `${modal.feature} messages for ${modal.path}` : `${modal.feature} message for ${modal.path}`}
                </Modal.Title>
            </Modal.Header>
            <Modal.Body style={{maxHeight: '65vh', overflowY: 'auto'}}>
                {multi && modal.help ? (
                    <div className='margin-bottom'>
                        <button
                            type='button'
                            className='btn btn-tertiary btn-block'
                            style={{textAlign: 'left'}}
                            onClick={() => setHelpOpen((current) => !current)}
                        >
                            {`${helpOpen ? '▾' : '▸'} Example & how notify posts work`}
                        </button>
                        {helpOpen && (
                            <div
                                className='help-text margin-top'
                                style={{whiteSpace: 'pre-wrap'}}
                            >
                                {modal.help}
                            </div>
                        )}
                    </div>
                ) : null}
                {multi ? (
                    <>
                        {messages.length <= 1 && (
                            <p className='help-text'>
                                {'No custom messages yet. Click + Add message to create a named template for CI jobs.'}
                            </p>
                        )}
                        {messages.slice(1).map((message, offset) => {
                            const index = offset + 1;
                            return (
                                <div
                                    key={message.rowKey}
                                    className='margin-bottom'
                                >
                                    <button
                                        type='button'
                                        className='btn btn-tertiary btn-block'
                                        style={{textAlign: 'left'}}
                                        onClick={() => toggle(index)}
                                    >
                                        {`${open[index] ? '▾' : '▸'} ${message.title || 'Untitled'}`}
                                    </button>
                                    {open[index] && (
                                        <div className='margin-top'>
                                            <label htmlFor={`gitlab-message-title-${index}`}>
                                                {'Title'}
                                            </label>
                                            <input
                                                id={`gitlab-message-title-${index}`}
                                                className='form-control'
                                                type='text'
                                                value={message.title}
                                                placeholder='e.g. Coverage Report'
                                                onChange={(event) => updateMessage(index, {title: event.target.value})}
                                            />
                                            <label
                                                className='margin-top'
                                                htmlFor={`gitlab-message-template-${index}`}
                                            >
                                                {'Message'}
                                            </label>
                                            <textarea
                                                id={`gitlab-message-template-${index}`}
                                                className='form-control'
                                                rows={6}
                                                value={message.template}
                                                onChange={(event) => updateMessage(index, {template: event.target.value})}
                                            />
                                            <button
                                                type='button'
                                                className='btn btn-sm btn-tertiary margin-top'
                                                onClick={() => {
                                                    setMessages((current) => current.filter((_, messageIndex) => messageIndex !== index));
                                                    setOpen((current) => current.filter((_, messageIndex) => messageIndex !== index));
                                                }}
                                            >
                                                {'Remove'}
                                            </button>
                                        </div>
                                    )}
                                </div>
                            );
                        })}
                        <div className='margin-bottom'>
                            <button
                                type='button'
                                className='btn btn-tertiary'
                                onClick={() => {
                                    setMessages((current) => current.concat([{rowKey: newRowKey(), title: '', template: modal.defaultTemplate}]));
                                    setOpen((current) => current.concat([true]));
                                }}
                            >
                                {'+ Add message'}
                            </button>
                        </div>
                    </>
                ) : (
                    <>
                        <label htmlFor='gitlab-message-template'>
                            {'Message'}
                        </label>
                        <textarea
                            id='gitlab-message-template'
                            className='form-control'
                            rows={12}
                            value={template}
                            onChange={(event) => setTemplate(event.target.value)}
                        />
                    </>
                )}
                {!multi && modal.help ? (
                    <p
                        className='help-text'
                        style={{whiteSpace: 'pre-wrap'}}
                    >
                        {modal.help}
                    </p>
                ) : null}
                {error && (
                    <div className='error-text'>
                        {error}
                    </div>
                )}
            </Modal.Body>
            <Modal.Footer>
                <button
                    type='button'
                    className='btn btn-tertiary'
                    disabled={saving}
                    onClick={() => submit(true)}
                >
                    {'Clear'}
                </button>
                <button
                    type='button'
                    className='btn btn-primary'
                    disabled={saving}
                    onClick={() => submit(false)}
                >
                    {'Save'}
                </button>
            </Modal.Footer>
        </Modal>
    );
};

export default MessageTemplateModal;
