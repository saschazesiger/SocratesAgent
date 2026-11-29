// The files the person attaches to what they write: a message in the
// composer (composer.js), an answer in the questions dialog (askdialog.js).
// Each file is uploaded to its chat as soon as it is chosen, pasted or
// dropped (POST /api/chats/{id}/attachments, chatcompose.go), and what is
// sent then names it by what the upload answered: the server takes only
// files it handed out for that chat.
//
// An entry is one file being attached:
//
//   { key, name, mime, file, state, attachment, error, preview }
//
// `state` is "uploading", "ready" or "failed"; `file` is the browser's File
// (null for one kept from an earlier visit, keptFile), `attachment` what the
// upload answered, and `preview` the URL an image is drawn small from.

import { clientKey, errorMessage } from './api.js';
import { CSRF_HEADER } from './net.js';
import { html, raw, icon } from './ui.js';

/** uploadFile uploads one file to a chat and answers its attachment. */
export async function uploadFile(chatId, file) {
  const form = new FormData();
  form.append('file', file, file.name || 'pasted.png');
  let res;
  try {
    res = await fetch('/api/chats/' + encodeURIComponent(chatId) + '/attachments', {
      method: 'POST', body: form, credentials: 'same-origin', headers: CSRF_HEADER, signal: AbortSignal.timeout(120000),
    });
  } catch (err) {
    throw new Error(err && err.name === 'TimeoutError' ? 'The upload took too long.' : errorMessage(err));
  }
  if (res.status === 401) { location.href = '/login'; throw new Error('Signed out.'); }
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || 'The file could not be uploaded.');
  const attachment = (data.files || [])[0];
  if (!attachment) throw new Error('The file could not be uploaded.');
  return attachment;
}

// An image shows itself small while it is attached (not an SVG, which a
// page should not draw from a stranger).
const drawable = (mime) => String(mime || '').startsWith('image/') && mime !== 'image/svg+xml';

/** newFile is the entry of a file just chosen, before its upload. */
export function newFile(file) {
  return {
    key: clientKey(), name: file.name || 'Pasted image', mime: file.type || '', file, state: 'uploading',
    attachment: null, error: '', preview: drawable(file.type) ? URL.createObjectURL(file) : '',
  };
}

/**
 * keptFile is the entry of a file uploaded on an earlier visit, from its
 * attachment: an image is drawn from the chat's copy.
 */
export function keptFile(chatId, attachment) {
  const name = String(attachment.name || String(attachment.path || '').split('/').pop() || 'File');
  return {
    key: 'kept:' + attachment.path, name, mime: attachment.mime || '', file: null, state: 'ready', attachment, error: '',
    preview: drawable(attachment.mime) ? '/api/chats/' + encodeURIComponent(chatId) + '/attachments/' + encodeURIComponent(name) : '',
  };
}

/**
 * uploadEntry uploads an entry's file and keeps the outcome on it; `done`
 * is called once it is known. A kept file has nothing to upload.
 */
export async function uploadEntry(chatId, entry, done) {
  if (!entry.file) return;
  entry.state = 'uploading';
  entry.error = '';
  try {
    entry.attachment = await uploadFile(chatId, entry.file);
    entry.state = 'ready';
  } catch (err) {
    entry.state = 'failed';
    entry.error = errorMessage(err);
  }
  if (done) done(entry);
}

/** letGo lets go of the previews of entries no longer shown. */
export function letGo(list) {
  for (const entry of list) if (entry.preview && entry.preview.startsWith('blob:')) URL.revokeObjectURL(entry.preview);
}

/** filesReady says whether every entry has been uploaded. */
export const filesReady = (list) => list.every((entry) => entry.state === 'ready');

/** notReadyWords is why something with these files cannot go yet, or ''. */
export function notReadyWords(list) {
  if (filesReady(list)) return '';
  return list.some((entry) => entry.state === 'failed')
    ? 'A file was not uploaded. Try it again or remove it.' : 'Wait for the files to finish uploading.';
}

const FILE_WORDS = { uploading: 'Uploading', failed: 'Not uploaded' };

/**
 * filesHtml is the entries as chips: an image small, any other file by its
 * glyph, with its name, its state, Upload again for one that failed and
 * Remove. The buttons are data-action "file-retry" and "file-remove" with
 * the entry's data-key, and data-scope when `scope` says whose files these
 * are.
 */
export function filesHtml(list, scope = '') {
  const whose = scope ? html` data-scope="${scope}"` : '';
  return html`${list.map((entry) => html`<li class="so-attachment so-upload" data-ds-key="${entry.key}" data-state="${entry.state}">${
    entry.state === 'uploading' ? html`<span class="ds-spinner" aria-hidden="true"></span>`
      : entry.state !== 'failed' && entry.preview ? html`<img class="so-upload__preview" src="${entry.preview}" alt="">`
        : raw(icon(entry.state === 'failed' ? 'alertCircle' : String(entry.mime).startsWith('image/') ? 'image' : 'file', 16))
  }<span class="so-break so-upload__name">${entry.name}</span>${
    FILE_WORDS[entry.state] ? html`<span class="ds-meta">${FILE_WORDS[entry.state]}</span>` : ''
  }${entry.state === 'failed' ? html`<button class="ds-btn ds-btn--quiet ds-btn--icon ds-sm" type="button" data-action="file-retry" data-key="${entry.key}"${whose} aria-label="${'Upload ' + entry.name + ' again'}" data-tip="${'Upload again' + (entry.error ? ' (' + entry.error + ')' : '')}">${raw(icon('sync', 18))}</button>` : ''}<button class="ds-btn ds-btn--quiet ds-btn--icon ds-sm" type="button" data-action="file-remove" data-key="${entry.key}"${whose} aria-label="${'Remove ' + entry.name}" data-tip="Remove">${raw(icon('close', 16))}</button></li>`)}`;
}
