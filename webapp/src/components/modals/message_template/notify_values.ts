// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

// Notify placeholders are free-form: the server fills {{key}} from the "values" object the CI
// job sends, and {{text}} from the request's top-level text (server/notify.go notifyTemplateValues).
// These are only suggestions shown in the editor.

export type SuggestedValue = {
    key: string;
    hint: string;
};

export const SUGGESTED_VALUES: SuggestedValue[] = [
    {key: 'text', hint: 'The request\'s top-level "text". Needs nothing in "values".'},
    {key: 'branch', hint: 'Send $CI_COMMIT_REF_NAME as values.branch.'},
    {key: 'commit', hint: 'Send $CI_COMMIT_SHORT_SHA as values.commit.'},
    {key: 'pipeline_url', hint: 'Send $CI_PIPELINE_URL as values.pipeline_url.'},
];

// insertAt puts text at the cursor (replacing any selection) and returns the new value and caret.
export function insertAt(value: string, text: string, start: number, end: number): {value: string; caret: number} {
    return {value: value.slice(0, start) + text + value.slice(end), caret: start + text.length};
}
