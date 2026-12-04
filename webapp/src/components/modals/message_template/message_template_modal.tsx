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
    const [changeDefault, setChangeDefault] = useState(false);
    const [helpOpen, setHelpOpen] = useState(true);
    const [error, setError] = useState('');
    const [saving, setSaving] = useState(false);

    useEffect(() => {
        const next = multi ? withDefaultFirst(parseJobMessages(modal.messages), modal.defaultTemplate) : [];
        setTemplate(modal.template ?? '');
        setMessages(next);
        setOpen(next.map((_, index) => index === 0));
        setChangeDefault(Boolean(next[0] && next[0].template !== modal.defaultTemplate));
        setHelpOpen(true);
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
        if (multi && !changeDefault && payloadMessages[0]) {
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
            <Modal.Body>
                {multi && modal.help ? (
                    <div className='margin-bottom'>
                        <button
                            type='button'
                            className='btn btn-tertiary btn-block'
                            style={{textAlign: 'left'}}
                            onClick={() => setHelpOpen((current) => !current)}
                        >
                            {`${helpOpen ? '▾' : '▸'} How notify posts work`}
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
                {multi ? messages.map((message, index) => {
                    const isDefault = index === 0;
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
                                {`${open[index] ? '▾' : '▸'} ${isDefault ? defaultTitle : (message.title || 'Untitled')}`}
                            </button>
                            {open[index] && (
                                <div className='margin-top'>
                                    {isDefault ? (
                                        <div className='checkbox'>
                                            <label>
                                                <input
                                                    type='checkbox'
                                                    checked={changeDefault}
                                                    onChange={(event) => {
                                                        const accepted = event.target.checked;
                                                        setChangeDefault(accepted);
                                                        if (!accepted) {
                                                            updateMessage(0, {title: defaultTitle, template: modal.defaultTemplate});
                                                        }
                                                    }}
                                                />
                                                {` Change the default ${modal.feature} message`}
                                            </label>
                                        </div>
                                    ) : (
                                        <>
                                            <label htmlFor={`gitlab-message-title-${index}`}>
                                                {'Title'}
                                            </label>
                                            <input
                                                id={`gitlab-message-title-${index}`}
                                                className='form-control'
                                                type='text'
                                                value={message.title}
                                                placeholder='What this message is for'
                                                onChange={(event) => updateMessage(index, {title: event.target.value})}
                                            />
                                        </>
                                    )}
                                    <label
                                        className='margin-top'
                                        htmlFor={`gitlab-message-template-${index}`}
                                    >
                                        {'Message'}
                                    </label>
                                    <textarea
                                        id={`gitlab-message-template-${index}`}
                                        className='form-control'
                                        rows={isDefault ? 6 : 8}
                                        value={isDefault && !changeDefault ? modal.defaultTemplate : message.template}
                                        disabled={isDefault && !changeDefault}
                                        onChange={(event) => updateMessage(index, {template: event.target.value})}
                                    />
                                    {!isDefault && (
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
                                    )}
                                </div>
                            )}
                        </div>
                    );
                }) : (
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
                {multi && (
                    <button
                        type='button'
                        className='btn btn-tertiary'
                        onClick={() => {
                            setMessages((current) => current.concat([{rowKey: newRowKey(), title: '', template: modal.defaultTemplate}]));
                            setOpen((current) => current.concat([true]));
                        }}
                    >
                        {'Add message'}
                    </button>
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
