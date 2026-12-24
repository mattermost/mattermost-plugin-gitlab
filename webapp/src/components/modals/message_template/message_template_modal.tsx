// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import React, {useEffect, useRef, useState} from 'react';
import {useDispatch, useSelector} from 'react-redux';

import {Button} from '@mattermost/compass-ui/components/button';
import {Icon} from '@mattermost/compass-ui/components/icon';
import {Modal, ModalOverlay} from '@mattermost/compass-ui/components/modal';
import {SectionNotice} from '@mattermost/compass-ui/components/section-notice';
import {TextArea} from '@mattermost/compass-ui/components/text-area';
import {PlusIcon} from '@mattermost/compass-icons/components';

import {getMessageTemplateModal} from 'src/selectors';
import {closeMessageTemplateModal, saveMessageTemplate} from 'src/actions';
import {JobMessageDraft} from 'src/types';

import MessageCard from './message_card';
import {MAX_MESSAGES, MessageRow, RowErrors, TEMPLATE_MAX_LENGTH, buildPayload, customRows, newRow, validateRows} from './message_rows';
import {Markdown, NotifyHelp} from './template_help';

import './message_template_modal.css';

const FORM_ID = 'gitlab-message-template-form';

// Sits at the level of the web app's own modals so menus and tooltips still layer above it.
const MODAL_Z_INDEX = 1050;

const featureLabels: Record<string, string> = {
    notify: 'Notify messages',
    pipeline: 'Pipeline message',
    deployments: 'Deployment message',
    releases: 'Release message',
};

const MessageTemplateModal = () => {
    const dispatch = useDispatch();
    const modal = useSelector(getMessageTemplateModal);
    const multi = modal.feature === 'notify';

    const [template, setTemplate] = useState('');
    const [rows, setRows] = useState<MessageRow[]>([]);
    const [openKeys, setOpenKeys] = useState<Set<string>>(new Set());
    const [errors, setErrors] = useState<Record<string, RowErrors>>({});
    const [submitted, setSubmitted] = useState(false);
    const [serverError, setServerError] = useState('');
    const [saving, setSaving] = useState(false);
    const [confirmingReset, setConfirmingReset] = useState(false);
    const [focusKey, setFocusKey] = useState('');

    const titleRefs = useRef(new Map<string, HTMLInputElement>());
    const templateRef = useRef<HTMLTextAreaElement>(null);
    const errorRef = useRef<HTMLDivElement>(null);

    useEffect(() => {
        if (!modal.visible) {
            return;
        }

        // Always show one editable message: the first saved one, or an empty one to fill in.
        const existing = multi ? customRows(modal.messages) : [];
        const next = existing.length > 0 || !multi ? existing : [newRow()];
        setTemplate(modal.template ?? '');
        setRows(next);
        setOpenKeys(new Set(next.length > 0 ? [next[0].rowKey] : []));
        setErrors({});
        setSubmitted(false);
        setServerError('');
        setSaving(false);
        setConfirmingReset(false);
        setFocusKey(next.length > 0 ? next[0].rowKey : '');
    }, [modal.template, modal.messages, modal.path, modal.feature, modal.visible, multi]);

    // Focus the title of a message that was just shown or added.
    useEffect(() => {
        if (!focusKey) {
            return;
        }
        const input = titleRefs.current.get(focusKey);
        if (input) {
            input.focus();
            setFocusKey('');
        }
    }, [focusKey, rows, openKeys]);

    useEffect(() => {
        if (serverError) {
            errorRef.current?.scrollIntoView?.({block: 'nearest'});
        }
    }, [serverError]);

    const close = () => {
        dispatch(closeMessageTemplateModal());
    };

    const applyRows = (next: MessageRow[]) => {
        setRows(next);
        if (submitted) {
            setErrors(validateRows(next));
        }
    };

    const updateRow = (rowKey: string, patch: Partial<JobMessageDraft>) => {
        applyRows(rows.map((row) => (row.rowKey === rowKey ? {...row, ...patch} : row)));
    };

    const removeRow = (rowKey: string) => {
        applyRows(rows.filter((row) => row.rowKey !== rowKey));
        setOpenKeys((current) => {
            const next = new Set(current);
            next.delete(rowKey);
            return next;
        });
    };

    const addRow = () => {
        const row = newRow();
        applyRows(rows.concat(row));

        // Collapse the others so the new message is the one in view.
        setOpenKeys(new Set([row.rowKey]));
        setFocusKey(row.rowKey);
    };

    const toggleRow = (rowKey: string) => {
        setOpenKeys((current) => {
            const next = new Set(current);
            if (next.has(rowKey)) {
                next.delete(rowKey);
            } else {
                next.add(rowKey);
            }
            return next;
        });
    };

    const save = async (clear: boolean) => {
        setServerError('');
        let messages: JobMessageDraft[] = [];
        if (multi && !clear) {
            const found = validateRows(rows);
            setSubmitted(true);
            setErrors(found);
            const invalid = rows.filter((row) => found[row.rowKey]);
            if (invalid.length > 0) {
                setOpenKeys((current) => new Set([...current, ...invalid.map((row) => row.rowKey)]));
                setFocusKey(invalid[0].rowKey);
                return;
            }
            messages = buildPayload(rows, modal.defaultTemplate);
        }

        setSaving(true);
        const result = await saveMessageTemplate({
            channel_id: modal.channelId,
            path: modal.path,
            feature: modal.feature,
            template: clear || multi ? '' : template,
            messages,
            clear,
        })();
        setSaving(false);
        setConfirmingReset(false);
        if ('error' in result) {
            setServerError(result.error?.message || 'Could not save. Try again.');
            return;
        }
        close();
    };

    const handleSubmit = (event: React.FormEvent) => {
        event.preventDefault();
        save(false);
    };

    const resetLabel = multi ? 'Remove all messages' : 'Reset to default';
    const footerLeading = confirmingReset ? (
        <div
            className='gitlab-message-template__confirm'
            role='group'
            aria-label={resetLabel}
        >
            <span>{multi ? 'Remove every message for this channel?' : 'Go back to the standard card?'}</span>
            <Button
                type='button'
                emphasis='tertiary'
                size='small'
                destructive={true}
                loading={saving}
                onClick={() => save(true)}
            >
                {multi ? 'Remove all' : 'Reset'}
            </Button>
            <Button
                type='button'
                emphasis='quaternary'
                size='small'
                disabled={saving}
                onClick={() => setConfirmingReset(false)}
            >
                {'Keep'}
            </Button>
        </div>
    ) : (
        <Button
            type='button'
            emphasis='link'
            destructive={true}
            disabled={saving}
            onClick={() => setConfirmingReset(true)}
        >
            {resetLabel}
        </Button>
    );

    const footer = (
        <>
            <Button
                type='button'
                emphasis='tertiary'
                disabled={saving}
                onClick={close}
            >
                {'Cancel'}
            </Button>
            <Button
                type='submit'
                form={FORM_ID}
                loading={saving && !confirmingReset}
                disabled={saving}
            >
                {'Save'}
            </Button>
        </>
    );

    const atLimit = rows.length >= MAX_MESSAGES;

    return (
        <ModalOverlay
            open={modal.visible}
            zIndex={MODAL_Z_INDEX}
        >
            <Modal
                open={modal.visible}
                onClose={close}
                title={featureLabels[modal.feature] ?? `${modal.feature} message`}
                subtitle={modal.path}
                size={multi ? 'large' : 'medium'}
                footer={footer}
                footerLeading={footerLeading}
                initialFocusRef={templateRef}
                className='gitlab-message-template'
            >
                <form
                    id={FORM_ID}
                    className='gitlab-message-template__form'
                    onSubmit={handleSubmit}
                    noValidate={true}
                >
                    {serverError && (
                        <div ref={errorRef}>
                            <SectionNotice
                                role='alert'
                                type='danger'
                                title={serverError}
                            />
                        </div>
                    )}
                    {multi ? (
                        <>
                            {modal.help && <NotifyHelp help={modal.help}/>}
                            <div className='gitlab-message-template__list'>
                                {rows.map((row) => (
                                    <MessageCard
                                        key={row.rowKey}
                                        ref={(input) => {
                                            if (input) {
                                                titleRefs.current.set(row.rowKey, input);
                                            } else {
                                                titleRefs.current.delete(row.rowKey);
                                            }
                                        }}
                                        row={row}
                                        open={openKeys.has(row.rowKey)}
                                        errors={errors[row.rowKey]}
                                        onToggle={() => toggleRow(row.rowKey)}
                                        onChange={(patch) => updateRow(row.rowKey, patch)}
                                        onRemove={() => removeRow(row.rowKey)}
                                    />
                                ))}
                            </div>
                            <div className='gitlab-message-template__add'>
                                <Button
                                    type='button'
                                    emphasis='tertiary'
                                    size='small'
                                    leadingIcon={<Icon glyph={<PlusIcon/>}/>}
                                    disabled={atLimit}
                                    onClick={addRow}
                                >
                                    {'Add message'}
                                </Button>
                                {atLimit && (
                                    <span className='gitlab-message-template__hint'>
                                        {`A channel can have up to ${MAX_MESSAGES} messages.`}
                                    </span>
                                )}
                            </div>
                        </>
                    ) : (
                        <>
                            <TextArea
                                ref={templateRef}
                                id='gitlab-message-template'
                                label='Message'
                                rows={10}
                                maxLength={TEMPLATE_MAX_LENGTH}
                                showCharacterCount={true}
                                value={template}
                                placeholder='Leave empty to use the standard card.'
                                onChange={(event) => setTemplate(event.target.value)}
                            />
                            {modal.help && <Markdown text={modal.help}/>}
                        </>
                    )}
                </form>
            </Modal>
        </ModalOverlay>
    );
};

export default MessageTemplateModal;
