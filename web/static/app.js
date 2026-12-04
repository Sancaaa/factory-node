'use strict';

// Copied from infra-node web/static/app.js on 2026-12-03, trimmed for factory-node.
//
// The whole UI in one file, read top to bottom:
//   1. helpers   h(), icons, the row menu, dialogs, api()
//   2. login     the page before anybody is known (with the authenticator steps)
//   3. pages     Apps (Overview and App page), History, Users, Settings, Profile
//   4. shell     the sidebar, the router, start
//
// Nothing here is a security boundary: the server checks the session and the
// role on every request (internal/web). Hiding a button is only politeness.
// Every text from the server goes in as a text node (h() never builds HTML).
// There is no inline script or style, so the strict Content-Security-Policy
// of internal/web/security.go holds.

// ---------------------------------------------------------------- helpers

// kit:begin dom — from otherDashboard/kit (OD-36): edit it there, then run kitcheck -sync
// h("div", {class: "x"}, "text", child) builds a DOM element. Strings become
// text nodes, never HTML: user names, host and pod names, and detail text come
// from people and machines, and anybody who can name a thing can name it
// "<img onerror=...>". So it must show up as plain text: never put such text
// into innerHTML.
function h(tag, attrs, ...children) {
  const el = document.createElement(tag);
  for (const [name, value] of Object.entries(attrs || {})) {
    if (value != null && value !== false) el.setAttribute(name, value);
  }
  for (const child of children.flat(Infinity)) {
    if (child != null && child !== false) el.append(child);
  }
  return el;
}

// An icon is one SVG path in a 16x16 box, built with createElementNS (SVG needs
// its own namespace) and still without innerHTML.
function icon(pathData) {
  const ns = 'http://www.w3.org/2000/svg';
  const svg = document.createElementNS(ns, 'svg');
  svg.setAttribute('viewBox', '0 0 16 16');
  const path = document.createElementNS(ns, 'path');
  path.setAttribute('d', pathData);
  svg.append(path);
  return svg;
}

// A button with a text label.
function button(label, className, onClick) {
  const b = h('button', { class: className, type: 'button' }, label);
  b.addEventListener('click', onClick);
  return b;
}

function pageHead(title, description, ...actions) {
  return h('header', { class: 'page-head' },
    h('div', {}, h('h1', {}, title), description ? h('p', { class: 'desc' }, description) : null),
    h('div', { class: 'page-actions' }, actions));
}

function sectionHead(title, description, ...actions) {
  return h('div', { class: 'section-head' },
    h('div', {}, h('h2', {}, title), description ? h('div', { class: 'sub' }, description) : null),
    h('div', { class: 'page-actions' }, actions));
}

function field(label, control, hint) {
  return h('label', { class: 'field' }, h('span', {}, label), control, hint ? h('span', { class: 'hint' }, hint) : null);
}

function input(attrs) {
  return h('input', { class: 'input', ...attrs });
}

function th(text, className) {
  return h('th', { class: className || null }, text);
}

function emptyText(text) {
  return h('div', { class: 'empty small' }, text);
}

// A status dot: green for good, amber for in progress, red for broken.
function dot(kind) {
  return h('span', { class: 'dot' + (kind && kind !== 'ok' ? ' ' + kind : '') });
}
// kit:end dom

// kit:begin icons — from otherDashboard/kit (OD-36): edit it there, then run kitcheck -sync
// The icons the kit's own helpers draw (16 by 16, for icon()). A tool's other
// icons are its own.
const ICON_COPY = 'M6 6h7v7.5H6zM3 10V2.5h7';
const ICON_CHECK = 'M3 8.5l3.2 3L13 4.5';
const ICON_MORE = 'M3 8h1.2M7.4 8h1.2M11.8 8h1.2';
// Copied from headnode web/app.js on 2026-12-04 (OD-34).
const ICON_EXTERNAL = 'M9 2.5h4.5V7M13.5 2.5L7.5 8.5M12 9.5v3A1 1 0 0 1 11 13.5H3.5a1 1 0 0 1-1-1V5A1 1 0 0 1 3.5 4h3';
// kit:end icons

const ICON_APPS = 'M2.5 2.5h4.5v4.5H2.5zM9 2.5h4.5v4.5H9zM2.5 9h4.5v4.5H2.5zM9 9h4.5v4.5H9z';
const ICON_SECURITY = 'M8 1.8l5 2v4c0 3-2.1 5.2-5 6.4-2.9-1.2-5-3.4-5-6.4v-4z';
const ICON_COMPLIANCE = 'M3 4.5l1.3 1.3L6.5 3.5M8.5 4.5h4.5M3 10.5l1.3 1.3 2.2-2.3M8.5 10.5h4.5';
const ICON_SECRETS = 'M5.5 10.5a3 3 0 1 1 2.1-.9M7.6 9.6L13 4.2M11 6.2l1.6 1.6';
const ICON_HISTORY ='M2.5 8a5.5 5.5 0 1 0 1.7-4M2.5 2.5v3h3M8 5v3.2l2 1.3';
const ICON_USERS = 'M6 7.5a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5zM1.5 13.5c0-2.5 2-4 4.5-4s4.5 1.5 4.5 4M11 3a2.3 2.3 0 0 1 0 4.4M12 9.7c1.6.4 2.5 1.6 2.5 3.8';
const ICON_PROFILE = 'M8 7.5a2.7 2.7 0 1 0 0-5.4 2.7 2.7 0 0 0 0 5.4zM2.5 14c0-2.6 2.5-4.2 5.5-4.2s5.5 1.6 5.5 4.2';
const ICON_SETTINGS = 'M2.5 4.5h11M2.5 8h11M2.5 11.5h11M10 3v3M5.5 6.5v3M10.5 10v3';

// The other dashboards this tool links to, in sidebar order: settings key and label.
const OTHER_DASHBOARDS = [
  ['headnode_url', 'Headnode'],
  ['infra_url', 'Infra-node'],
  ['orchestra_url', 'Orchestra-node'],
];

// kit:begin links — from otherDashboard/kit (OD-36): edit it there, then run kitcheck -sync
// An address goes into an href only when it is https: the server checks the
// same when it is saved, and this keeps a bad value from ever becoming a link.
function safeDashboardURL(url) {
  return typeof url === 'string' && /^https:\/\/[^\s]+$/.test(url) ? url : '';
}

// The links under the nav: other apps, so each opens in a new tab. Nothing
// when none is set. OTHER_DASHBOARDS is the tool's own list.
function otherDashboardLinks() {
  const links = (me && me.links) || {};
  const items = OTHER_DASHBOARDS
    .filter(([key]) => safeDashboardURL(links[key]))
    .map(([key, label]) => h('a', { href: links[key], target: '_blank', rel: 'noopener noreferrer' }, icon(ICON_EXTERNAL), label + ' ↗'));
  return items.length > 0 ? [h('div', { class: 'nav-label' }, 'Other dashboards'), ...items] : [];
}
// kit:end links

// A link to GitHub. Addresses come from GitHub's answers, so they are data:
// only one that starts with https://github.com/ becomes a link, anything else
// is shown as plain text.
function ghLink(url, text, className) {
  if (typeof url === 'string' && url.startsWith('https://github.com/')) {
    return h('a', { href: url, target: '_blank', rel: 'noopener noreferrer', class: className || null }, text);
  }
  return h('span', { class: className || null }, text);
}

// "5 min ago" for a time GitHub wrote as ISO 8601. The exact time is the tooltip.
function ago(iso) {
  const t = Date.parse(iso);
  if (Number.isNaN(t)) return h('span', {}, '—');
  const seconds = Math.max(0, Math.round((Date.now() - t) / 1000));
  let text;
  if (seconds < 60) text = seconds + ' s ago';
  else if (seconds < 3600) text = Math.floor(seconds / 60) + ' min ago';
  else if (seconds < 86400) text = Math.floor(seconds / 3600) + ' h ago';
  else text = Math.floor(seconds / 86400) + ' d ago';
  return h('span', { title: new Date(t).toLocaleString() }, text);
}

// The same for a time the server wrote as unix seconds (a press).
function unixAgo(seconds) {
  return ago(new Date(seconds * 1000).toISOString());
}

// kit:begin server-line — from otherDashboard/kit (OD-36): edit it there, then run kitcheck -sync
// Copied from headnode web/app.js on 2026-12-04 (OD-33).
// "3d 4h", "3h 12m" or "12m": how long the server has been up.
function formatDuration(sec) {
  const days = Math.floor(sec / 86400);
  const hours = Math.floor((sec % 86400) / 3600);
  const minutes = Math.floor((sec % 3600) / 60);
  if (days > 0) return days + 'd ' + hours + 'h';
  if (hours > 0) return hours + 'h ' + minutes + 'm';
  return minutes + 'm';
}

// The line under the tool's name: the server's version and how long it has
// been up. /api/me and the login answer carry the version and the start time;
// the browser counts the uptime, so no request is needed to keep it current.
function renderServerLine() {
  const line = document.getElementById('server-line');
  if (!line) return;
  if (!me || !me.server_version) {
    line.textContent = '';
    return;
  }
  const sec = Math.max(0, Math.floor((Date.now() - new Date(me.server_started_at)) / 1000));
  line.textContent = me.server_version + ' · up ' + formatDuration(sec);
}

setInterval(renderServerLine, 30000);
// kit:end server-line

// What a run is doing, in a word, and the colour of its dot.
function runState(run) {
  if (run.status !== 'completed') {
    return { text: run.status === 'in_progress' ? 'running' : (run.status || 'unknown').replace(/_/g, ' '), kind: 'warn' };
  }
  const text = (run.conclusion || 'completed').replace(/_/g, ' ');
  if (run.conclusion === 'success') return { text, kind: 'ok' };
  if (run.conclusion === 'failure' || run.conclusion === 'timed_out' || run.conclusion === 'startup_failure') return { text, kind: 'fail' };
  return { text, kind: 'off' };
}

// Why a run failed (FN7), the same on the card, the App page and a button's
// last press: the jobs as chips, then the failed job's first error line. The
// server only sends `failure` for a finished, failed run. Everything in it is
// text, and a job's link is made only if it is on github.com (ghLink).
function jobMark(job) {
  if (job.status !== 'completed') return '⏳';
  if (job.conclusion === 'success') return '✓';
  if (job.conclusion === 'failure' || job.conclusion === 'timed_out') return '✗';
  return '–';
}

function failureBlock(run) {
  const f = run.failure;
  if (!f) return null;
  const chips = f.jobs.map((job, i) => [
    i > 0 ? h('span', { class: 'run-meta' }, ' · ') : null,
    ghLink(job.url, job.name + ' ' + jobMark(job),
      'job-chip' + (jobMark(job) === '✗' ? ' job-failed' : '')),
  ]);
  let note = null;
  if (f.message) {
    note = h('div', { class: 'failure-note' },
      f.failed_job ? f.failed_job + ': ' : '', f.message,
      f.more > 0 ? [' ', ghLink(run.html_url, '+' + f.more + ' more', 'run-meta')] : null);
  } else if (f.hint || f.error) {
    note = h('div', { class: 'failure-note run-meta' }, f.hint || f.error);
  }
  if (chips.length === 0 && !note) return null;
  return h('div', { class: 'failure' },
    chips.length > 0 ? h('div', { class: 'failure-chips' }, chips) : null,
    note);
}

// "4.0 MB" for a file size in bytes.
function fileSize(bytes) {
  if (!(bytes >= 0)) return '';
  if (bytes < 1024) return bytes + ' B';
  if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + ' KB';
  return (bytes / (1024 * 1024)).toFixed(1) + ' MB';
}

// The download link of a release file. It is a plain link to this tool's own
// route: the server checks the login, then sends the browser on to GitHub's
// short-lived address (OD-28). Nothing from GitHub is used as an address here,
// only the numbers the server read; the name is text.
function downloadLink(app, asset) {
  return h('a', { href: '/api/apps/' + encodeURIComponent(String(app.id)) + '/assets/' + encodeURIComponent(String(asset.id)) + '/download' },
    asset.name, ' ⤓');
}

// kit:begin copy — from otherDashboard/kit (OD-36): edit it there, then run kitcheck -sync
// The clipboard API only works on https and localhost, and a dashboard is often
// opened over plain http on a LAN address. So when it refuses, a hidden text box
// is selected and copied the old way. The box goes inside the open dialog if
// there is one: the rest of the page cannot be focused while a dialog is modal.
async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch (err) { /* not allowed here: use the old way */ }
  const box = h('textarea', { class: 'clipboard-helper', readonly: '' });
  box.value = text;
  (document.querySelector('dialog[open]') || document.body).append(box);
  box.select();
  let ok = false;
  try { ok = document.execCommand('copy'); } catch (err) { /* ok stays false */ }
  box.remove();
  return ok;
}

function copyButton(label, getText) {
  const b = h('button', { class: 'btn btn-small', type: 'button' }, icon(ICON_COPY), label);
  b.addEventListener('click', async () => {
    const ok = await copyText(getText());
    b.replaceChildren(icon(ok ? ICON_CHECK : ICON_COPY), ok ? 'Copied' : 'Could not copy');
    setTimeout(() => b.replaceChildren(icon(ICON_COPY), label), 1500);
  });
  return b;
}

// A line to copy: the text, and a Copy button.
function codeBlock(text) {
  return h('div', { class: 'code-block' }, h('pre', {}, text), copyButton('Copy', () => text));
}
// kit:end copy

// kit:begin menu — from otherDashboard/kit (OD-36): edit it there, then run kitcheck -sync
// The menu of a "⋯" button. At most one is open at a time.
let openMenu = null;

function closeMenu() {
  if (!openMenu) return;
  openMenu.menu.remove();
  // so the user button does not stay marked as open
  const trigger = openMenu.anchor.querySelector('[aria-expanded="true"]');
  if (trigger) trigger.setAttribute('aria-expanded', 'false');
  openMenu = null;
}

// items: [{label, run, danger}]
function rowMenu(items, label) {
  const anchor = h('div', { class: 'menu-anchor' });
  const trigger = h('button', { class: 'icon-button', type: 'button', title: label || 'More actions', 'aria-label': label || 'More actions' }, icon(ICON_MORE));
  trigger.addEventListener('click', () => {
    const wasOpen = openMenu && openMenu.anchor === anchor;
    closeMenu();
    if (wasOpen) return;
    const menu = h('div', { class: 'menu', role: 'menu' },
      items.filter(Boolean).map((item) => button(item.label, 'menu-item' + (item.danger ? ' danger-text' : ''), () => {
        closeMenu();
        item.run();
      })));
    anchor.append(menu);
    openMenu = { anchor, menu };
  });
  anchor.append(trigger);
  return anchor;
}

document.addEventListener('mousedown', (event) => {
  if (openMenu && !event.target.closest('.menu-anchor')) closeMenu();
});
document.addEventListener('keydown', (event) => {
  if (event.key === 'Escape') closeMenu();
});
// kit:end menu

// kit:begin user — from otherDashboard/kit (OD-36): edit it there, then run kitcheck -sync
// Copied from headnode web/app.js (renderUserBox) on 2026-12-04, OD-31.
const PICTURE = '/sadaharu.jpg'; // the same picture for every user (headnode's D-69)

function roleLabel(role) {
  return role.charAt(0).toUpperCase() + role.slice(1);
}

// The user block at the bottom of the sidebar: picture, name and role as one
// button. It opens a small menu with Profile and Log out, so a stray click
// cannot log anyone out (headnode's docs/design.md).
function userBlock() {
  const anchor = h('div', { class: 'menu-anchor user-anchor' });
  const trigger = h('button', { class: 'user user-button', type: 'button', 'aria-haspopup': 'menu', 'aria-expanded': 'false' },
    h('img', { class: 'avatar', src: PICTURE, alt: '' }),
    h('div', { class: 'user-text' },
      h('div', { class: 'user-name' }, me.username),
      h('div', { class: 'sub' }, roleLabel(me.role))));
  trigger.addEventListener('click', () => {
    const wasOpen = openMenu && openMenu.anchor === anchor;
    closeMenu();
    if (wasOpen) return;
    const profile = h('a', { class: 'menu-item', href: '#/profile', role: 'menuitem' }, 'Profile');
    profile.addEventListener('click', () => closeMenu());
    const logOut = button('Log out', 'menu-item danger-text', async () => {
      closeMenu();
      await api('POST', '/api/logout');
      showLogin();
    });
    const menu = h('div', { class: 'menu user-menu', role: 'menu' }, profile, logOut);
    anchor.append(menu);
    openMenu = { anchor, menu };
    trigger.setAttribute('aria-expanded', 'true');
  });
  anchor.append(trigger);
  return anchor;
}
// kit:end user

// kit:begin api — from otherDashboard/kit (OD-36): edit it there, then run kitcheck -sync
// One place for talking to the server. It never throws on an HTTP error: the
// caller looks at ok / status / data. data is always an object, and when ok is
// false data.error always holds a sentence to show, so a caller never has to
// guard against a missing body (OD-32). A 401 anywhere but the login itself
// means the session is over (it expired, or somebody ended it), so it goes
// back to the login page at once.
async function api(method, path, body) {
  const options = { method };
  if (body !== undefined) {
    options.headers = { 'Content-Type': 'application/json' };
    options.body = JSON.stringify(body);
  }
  let resp;
  try {
    resp = await fetch(path, options);
  } catch (err) {
    return { ok: false, status: 0, data: { error: 'Cannot reach the server.' } };
  }
  let data = null;
  try { data = await resp.json(); } catch (err) { /* no body, or not JSON */ }
  if (!data || typeof data !== 'object') data = {};
  if (!resp.ok && !data.error) data.error = 'Request failed (HTTP ' + resp.status + ').';
  if (resp.status === 401 && path !== '/api/login') sessionEnded();
  return { ok: resp.ok, status: resp.status, data };
}

function sessionEnded() {
  if (me) showLogin('Your session ended. Log in again.');
}

// The usual onSubmit of a dialog: send the request, and give back the error
// sentence when it failed, or nothing when it worked.
async function submitting(method, path, body) {
  const r = await api(method, path, body);
  return r.ok ? null : r.data.error;
}
// kit:end api

// kit:begin dialog — from otherDashboard/kit (OD-36): edit it there, then run kitcheck -sync
// A pop-up form on the browser's own <dialog>. onSubmit returns an error
// sentence to show (the dialog stays open), KEEP_OPEN when the dialog showed a
// result of its own, or nothing when it worked. With no submitLabel the dialog
// only shows something, and its one button is Close.
const KEEP_OPEN = Symbol('keep the dialog open');

function openDialog({ title, body, submitLabel, danger = false, wide = false, busyLabel = 'Working…', onSubmit }) {
  const error = h('div', { class: 'form-error', role: 'alert' });
  const submit = h('button', { class: danger ? 'btn btn-danger' : 'btn btn-primary', type: 'submit' }, submitLabel);
  const cancel = button(submitLabel ? 'Cancel' : 'Close', 'btn', () => dlg.close());
  const form = h('form', {}, h('h2', { class: 'dialog-title' }, title), body, error,
    h('div', { class: 'dialog-actions' }, cancel, submitLabel ? submit : null));
  const dlg = h('dialog', { class: wide ? 'dialog dialog-wide' : 'dialog' }, form);

  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    submit.disabled = true;
    submit.textContent = busyLabel; // some actions take a few seconds
    error.textContent = '';
    const message = await onSubmit();
    if (message === KEEP_OPEN) {
      submit.disabled = false;
      submit.textContent = submitLabel;
      return;
    }
    if (message) {
      error.textContent = message;
      submit.disabled = false;
      submit.textContent = submitLabel;
      return;
    }
    dlg.close();
  });
  dlg.addEventListener('close', () => dlg.remove());
  document.body.append(dlg);
  dlg.showModal();
  return dlg;
}
// kit:end dialog

// ------------------------------------------------------------------- login

const view = document.getElementById('view');
const nav = document.getElementById('nav');
let me = null; // the person who is logged in, from /api/me

// Called by the kit's showLogin: what is shown only to somebody logged in goes.
function leaveApp() {
  document.getElementById('banner').replaceChildren();
}

// kit:begin login — from otherDashboard/kit (OD-36): edit it there, then run kitcheck -sync
// The tool's name and logo, read from the sidebar, so the login screens show
// each tool's own (OD-35) and this code names none.
function toolName() {
  return document.querySelector('.sidebar .org-text').firstElementChild.textContent.trim();
}

function loginHeading() {
  const logo = document.querySelector('.sidebar .org-logo');
  return h('div', { class: 'org' }, h('img', { class: 'org-logo', src: logo.getAttribute('src'), alt: '' }), toolName());
}

function codeInput() {
  return input({ type: 'text', name: 'code', inputmode: 'numeric', autocomplete: 'one-time-code', maxlength: '12', placeholder: '123456', required: '' });
}

// The second step of a login: the password again with the one-time code. The
// password is held only in this closure, never stored.
function submitCode(form, username, password, code, error, submit) {
  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    submit.disabled = true;
    error.textContent = '';
    const r = await api('POST', '/api/login', { username, password, code: code.value.trim() });
    if (!r.ok) {
      error.textContent = r.data.error;
      code.value = '';
      code.focus();
      submit.disabled = false;
      return;
    }
    me = r.data;
    showApp();
  });
}

// The login page: the sidebar is hidden (body.logged-out) and the card sits on
// the app background. Every account has two-factor authentication (OD-22), so
// a right password leads to the code step, or to setting it up the first time.
function showLogin(message) {
  me = null;
  closeMenu();
  leaveApp();
  document.title = 'Log in · ' + toolName();
  document.body.classList.add('logged-out');
  document.querySelectorAll('dialog').forEach((d) => d.close());
  document.getElementById('nav').replaceChildren();
  document.getElementById('sidebar-foot').replaceChildren();
  document.getElementById('server-line').textContent = '';

  const name = input({ type: 'text', name: 'username', autocomplete: 'username', autocapitalize: 'none', spellcheck: 'false', required: '' });
  const password = input({ type: 'password', name: 'password', autocomplete: 'current-password', required: '' });
  const error = h('div', { class: 'form-error', role: 'alert' }, message || '');
  const submit = h('button', { class: 'btn btn-primary', type: 'submit' }, 'Log in');
  const form = h('form', { class: 'login' },
    loginHeading(),
    field('Username', name),
    field('Password', password),
    error, submit);

  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    submit.disabled = true;
    error.textContent = '';
    const username = name.value;
    const pass = password.value;
    const r = await api('POST', '/api/login', { username, password: pass });
    if (!r.ok) {
      error.textContent = r.data.error;
      password.value = '';
      submit.disabled = false;
      return;
    }
    if (r.data.totp_setup) {
      showTOTPSetup(username, pass, r.data.secret, r.data.otpauth_uri);
      return;
    }
    if (r.data.totp_required) {
      showTOTPCode(username, pass);
      return;
    }
    me = r.data;
    showApp();
  });

  view.replaceChildren(form);
  name.focus();
}

function showTOTPSetup(username, password, secret, otpauthURI) {
  const code = codeInput();
  const error = h('div', { class: 'form-error', role: 'alert' });
  const submit = h('button', { class: 'btn btn-primary', type: 'submit' }, 'Verify and log in');
  const back = button('Back', 'btn', () => showLogin());
  const form = h('form', { class: 'login login-wide' },
    loginHeading(),
    h('p', { class: 'sub' }, 'Two-factor authentication is required for every account. Add this key to your authenticator app (Google Authenticator, 1Password, Authy, etc.), then enter the 6-digit code.'),
    h('div', { class: 'login-label' }, 'Secret key (Base32)'),
    codeBlock(secret),
    h('div', { class: 'login-label' }, 'Authenticator URI'),
    codeBlock(otpauthURI),
    field('One-time code', code),
    h('div', { class: 'login-back' }, back),
    error, submit);
  submitCode(form, username, password, code, error, submit);

  view.replaceChildren(form);
  code.focus();
}

function showTOTPCode(username, password) {
  const code = codeInput();
  const error = h('div', { class: 'form-error', role: 'alert' });
  const submit = h('button', { class: 'btn btn-primary', type: 'submit' }, 'Verify');
  const back = button('Back', 'btn', () => showLogin());
  const form = h('form', { class: 'login' },
    loginHeading(),
    h('p', { class: 'sub' }, 'Enter the 6-digit code from your authenticator app for ' + username + '.'),
    field('One-time code', code),
    h('div', { class: 'login-back' }, back),
    error, submit);
  submitCode(form, username, password, code, error, submit);

  view.replaceChildren(form);
  code.focus();
}
// kit:end login

// ------------------------------------------------------------------- pages

function isAdmin() { return me.role === 'admin'; }

// A page that keeps itself up to date returns { refresh }. route() calls it
// every few seconds, but only while this tab is visible (document.
// visibilityState): nobody looking means no calls, to GitHub or to this server.
// refresh() returns how many seconds to wait before the next time, which the
// server decides (10, or 60 when GitHub's rate limit is nearly used up).

// The Overview: one card per app, with the latest run of each workflow on the
// default branch.
async function appsPage(container) {
  const status = h('div');
  const grid = h('div', { class: 'cards' });
  container.replaceChildren(
    pageHead('Apps', 'The latest run of each workflow on the default branch. It refreshes while this page is open.'),
    status, grid);
  let seconds = 10;

  async function load() {
    const r = await api('GET', '/api/apps');
    if (!r.ok) {
      status.replaceChildren(notice(r.data.error));
      return seconds;
    }
    seconds = r.data.refresh_seconds || 10;
    status.replaceChildren();
    if (r.data.apps.length === 0) {
      status.replaceChildren(h('p', { class: 'empty' }, 'No apps yet. ',
        isAdmin() ? h('span', {}, 'Add a GitHub account and an app in ', h('a', { href: '#/settings' }, 'Settings'), '.') : 'An admin adds them in Settings.'));
    }
    grid.replaceChildren(...r.data.apps.map(appCard));
    return seconds;
  }
  await load();
  return {
    refresh: async () => {
      const next = await load();
      if (isAdmin()) showBanner();
      return next;
    },
  };
}

function appCard(app) {
  const runs = app.runs.map((run) => {
    const state = runState(run);
    return [
      h('div', { class: 'run-line' },
        dot(state.kind),
        h('span', { class: 'run-name' }, run.name || 'workflow'),
        h('span', {}, state.text),
        h('span', { class: 'run-meta' }, run.head_branch || ''),
        h('span', { class: 'run-meta' }, ago(run.created_at)),
        ghLink(run.html_url, 'GitHub ↗', 'run-meta')),
      failureBlock(run),
    ];
  });
  return h('section', { class: 'card' },
    h('div', { class: 'card-head' },
      h('a', { href: '#/apps/' + app.id, class: 'card-title' }, app.name),
      ghLink(app.url, app.owner + '/' + app.repo, 'card-repo')),
    app.error ? h('div', { class: 'form-error' }, app.error) : null,
    !app.error && runs.length === 0 ? emptyText('No runs yet on ' + (app.default_branch || 'the default branch') + '.') : null,
    runs,
    cardRelease(app),
    cardEnvironments(app),
    app.buttons.length > 0 ? h('div', { class: 'button-lines' }, app.buttons.map((b) => buttonLine(app, b))) : null);
}

// The latest release on a card: its tag, its age, and its files to download.
function cardRelease(app) {
  if (app.release) {
    const r = app.release;
    return h('div', { class: 'run-line' },
      h('span', { class: 'run-name' }, r.tag),
      r.prerelease ? h('span', { class: 'tag' }, 'pre-release') : null,
      h('span', { class: 'run-meta' }, ago(r.published_at)),
      r.assets.map((a) => [downloadLink(app, a), h('span', { class: 'run-meta' }, fileSize(a.size))]));
  }
  // The repository's own error is already on the card; do not say it twice.
  if (app.release_error && !app.error) return h('div', { class: 'form-error' }, 'Releases: ' + app.release_error);
  return null;
}

// Where each version runs (FN8), in one line: "staging v1.0.4 · production
// v1.0.2 (2 behind)". The server sends none when it could not read the runs.
function cardEnvironments(app) {
  if (!app.environments || app.environments.length === 0) return null;
  return h('div', { class: 'run-line' }, app.environments.map((env, i) => [
    i > 0 ? h('span', { class: 'run-meta' }, '·') : null,
    h('span', { class: 'run-name' }, env.name),
    h('span', {}, env.version),
    env.behind > 0 ? h('span', { class: 'run-meta' }, '(' + env.behind + ' behind)') : null,
  ]));
}

// ----------------------------------------------------------------- buttons

// What a button's last press came to, as pieces for one line: its state (the
// run's own status once the run is found), who pressed and when, and the link.
// Everything from the server goes in as text (h() never builds HTML), and a
// link only if it is on github.com (ghLink).
function lastPress(last) {
  if (!last) return [h('span', { class: 'run-meta' }, 'never pressed')];
  const who = h('span', { class: 'run-meta' }, last.username + ' · ', unixAgo(last.created_at));
  switch (last.state) {
    case 'dispatched':
      return [dot('warn'), h('span', {}, 'starting, looking for the run…'), who];
    case 'failed':
      return [dot('fail'), h('span', {}, 'GitHub refused'), who, h('div', { class: 'form-error press-note' }, last.error)];
    case 'not_found':
      return [dot('off'), h('span', {}, 'run not found'), who, h('div', { class: 'form-error press-note' }, last.error)];
    default: { // found
      const link = ghLink(last.run_url, 'GitHub ↗', 'run-meta');
      if (last.run) {
        const state = runState(last.run);
        return [dot(state.kind), h('span', {}, state.text), who, link, failureBlock(last.run)];
      }
      return [dot('off'), h('span', {}, 'run found'), who, link,
        last.run_error ? h('div', { class: 'form-error press-note' }, last.run_error) : null];
    }
  }
}

// One button on a card: the Run button (disabled when this person's role is too
// low, since the server would refuse), and its last press.
function buttonLine(app, btn) {
  const label = btn.label + (btn.strong_confirm ? ' ⚠' : '');
  const run = btn.can_press
    ? button(label, 'btn btn-small', () => pressDialog(app, btn))
    : h('button', { class: 'btn btn-small', type: 'button', disabled: '', title: 'Only ' + btn.role + 's can press this button.' }, label);
  const gated = btn.gated
    ? h('span', { class: 'tag', title: 'Refused when the security summary is missing, stale or has critical findings.' }, 'gated')
    : null;
  return h('div', { class: 'button-line' }, run, gated, lastPress(btn.last));
}

// The confirm dialog of a press. Nothing is hidden, for learning: it shows the
// exact call the server makes, with the asked values filling in as they are
// typed. The request_id is made by the server, so it is only named here.
function pressDialog(app, btn) {
  const asked = {};
  const fields = [];
  for (const inp of btn.inputs) {
    if (!inp.ask) continue;
    const el = input({ type: 'text', autocomplete: 'off', autocapitalize: 'none', spellcheck: 'false', maxlength: '200', required: '' });
    asked[inp.name] = el;
    fields.push(field(inp.label || inp.name, el, 'Must match ' + inp.pattern));
  }
  const confirm = btn.strong_confirm
    ? input({ type: 'text', autocomplete: 'off', autocapitalize: 'none', spellcheck: 'false', required: '' })
    : null;

  const fixed = btn.inputs.filter((inp) => !inp.ask);
  const facts = h('dl', { class: 'facts' },
    h('dt', {}, 'App'), h('dd', {}, app.name + ' (' + app.owner + '/' + app.repo + ')'),
    h('dt', {}, 'Workflow'), h('dd', {}, btn.workflow),
    h('dt', {}, 'Ref'), h('dd', {}, btn.ref),
    fixed.length > 0 ? [h('dt', {}, 'Inputs'), h('dd', {}, fixed.map((inp) => inp.name + ' = ' + (inp.value || '')).join(', '))] : null);

  const call = h('pre', {});
  function callText() {
    const inputs = {};
    for (const inp of btn.inputs) {
      inputs[inp.name] = inp.ask ? (asked[inp.name].value || '<typed above>') : (inp.value || '');
    }
    inputs.request_id = '<made by the server>';
    return 'POST /repos/' + app.owner + '/' + app.repo + '/actions/workflows/' + btn.workflow + '/dispatches\n' +
      JSON.stringify({ ref: btn.ref, inputs }, null, 2);
  }
  function showCall() { call.textContent = callText(); }
  Object.values(asked).forEach((el) => el.addEventListener('input', showCall));
  showCall();

  // The same press, as the dialog sends it. A reason is only sent to override
  // the security gate; the server decides whether it is accepted.
  function send(reason) {
    const values = {};
    for (const [name, el] of Object.entries(asked)) values[name] = el.value;
    const body = { confirm: confirm ? confirm.value : '', values };
    if (reason) body.override_reason = reason;
    return api('POST', '/api/buttons/' + btn.id + '/run', body);
  }

  // What the gate said is data from the server and goes in as text. Only an
  // admin gets the reason field; the server refuses everybody else anyway.
  const gateBox = h('div', { class: 'gate-box' });
  function showGate(problems) {
    const parts = [
      h('div', { class: 'cmd-label-plain' }, 'Why the security gate refused'),
      h('ul', { class: 'gate-list' }, problems.map((p) => h('li', {}, p))),
    ];
    if (isAdmin()) {
      const reason = h('textarea', { class: 'input', rows: '3', maxlength: '500', placeholder: 'Why is it safe to run anyway? 10 to 500 characters, one line.' });
      const message = h('div', { class: 'form-error', role: 'alert' });
      const go = button('Override and run', 'btn btn-danger', async () => {
        go.disabled = true;
        message.textContent = '';
        const r = await send(reason.value);
        if (r.ok || r.status === 502) {
          dlg.close();
          route();
          return;
        }
        message.textContent = r.data.error;
        go.disabled = false;
      });
      parts.push(field('Reason for the override', reason, 'It goes to History with the summaries it overrides.'), message, go);
    } else {
      parts.push(h('p', { class: 'sub' }, 'An admin can override with a reason.'));
    }
    gateBox.replaceChildren(...parts);
  }

  const dlg = openDialog({
    title: 'Run ' + btn.label + '?',
    submitLabel: 'Run',
    danger: btn.strong_confirm,
    body: [
      facts,
      fields,
      confirm ? field('Type the app name to confirm', confirm, 'Type ' + app.name + ' exactly.') : null,
      h('div', { class: 'cmd-label-plain' }, 'The call this makes to GitHub'),
      h('div', { class: 'api-call' }, call),
      gateBox,
    ],
    onSubmit: async () => {
      gateBox.replaceChildren();
      const r = await send('');
      // The security gate (FN9) refused: list why, and offer the override.
      if (r.status === 409 && Array.isArray(r.data.gate)) {
        showGate(r.data.gate);
        return 'The security gate refused this press.';
      }
      // Started, or refused by GitHub: either way the card has something new to show.
      if (r.ok || r.status === 502) route();
      return r.ok ? null : r.data.error;
    },
  });
  dlg.classList.add('dialog-wide');
}

function inputsText(btn) {
  if (btn.inputs.length === 0) return '—';
  return btn.inputs.map((inp) => inp.ask ? inp.name + ' (asked)' : inp.name + ' = ' + (inp.value || '')).join(', ');
}

// One input of the editor: a name, and either a fixed value or a label and a
// pattern for what is typed at press time.
function inputRow(inp, remove) {
  const name = input({ type: 'text', placeholder: 'name', autocomplete: 'off', autocapitalize: 'none', spellcheck: 'false', maxlength: '64', value: inp.name || '' });
  const kind = h('select', { class: 'input' },
    h('option', { value: 'fixed', selected: !inp.ask }, 'fixed value'),
    h('option', { value: 'ask', selected: !!inp.ask }, 'asked when pressed'));
  const value = input({ type: 'text', placeholder: 'value', autocomplete: 'off', spellcheck: 'false', maxlength: '500', value: inp.value || '' });
  const label = input({ type: 'text', placeholder: 'label of the field', autocomplete: 'off', maxlength: '60', value: inp.label || '' });
  const pattern = input({ type: 'text', placeholder: 'pattern, e.g. v?[0-9]+\\.[0-9]+\\.[0-9]+', autocomplete: 'off', spellcheck: 'false', maxlength: '200', value: inp.pattern || '' });
  value.classList.add('wide');
  label.classList.add('wide');
  pattern.classList.add('wide');
  const row = h('div', { class: 'input-row' }, name, kind, value, label, pattern,
    button('Remove input', 'btn btn-small wide', () => { row.remove(); remove(); }));
  function sync() {
    const ask = kind.value === 'ask';
    value.hidden = ask;
    label.hidden = !ask;
    pattern.hidden = !ask;
  }
  kind.addEventListener('change', sync);
  sync();
  row.read = () => (kind.value === 'ask'
    ? { name: name.value, ask: true, label: label.value, pattern: pattern.value }
    : { name: name.value, value: value.value });
  return row;
}

// Add or edit a button (admin). The workflow comes from the repository's own
// list; a file name can also be typed. The ref and the inputs are the admin's:
// an operator never types them.
function buttonDialog(app, workflows, existing) {
  const b = existing || { label: '', workflow: '', ref: 'main', inputs: [], role: 'operator', strong_confirm: false, gated: false, position: null };
  const label = input({ type: 'text', autocomplete: 'off', maxlength: '40', value: b.label, required: '' });
  const files = workflows.map((w) => ({ file: w.path.split('/').pop(), name: w.name }));
  const list = h('datalist', { id: 'workflow-files' },
    files.map((f) => h('option', { value: f.file }, f.name)));
  const workflow = input({ type: 'text', list: 'workflow-files', placeholder: 'deploy.yml', autocomplete: 'off', autocapitalize: 'none', spellcheck: 'false', value: b.workflow, required: '' });
  const ref = input({ type: 'text', autocomplete: 'off', autocapitalize: 'none', spellcheck: 'false', value: b.ref, required: '' });
  const role = h('select', { class: 'input' },
    h('option', { value: 'operator', selected: b.role === 'operator' }, 'operators and admins'),
    h('option', { value: 'admin', selected: b.role === 'admin' }, 'admins only'));
  const strong = h('input', { type: 'checkbox', checked: b.strong_confirm ? '' : null });
  const gated = h('input', { type: 'checkbox', checked: b.gated ? '' : null });
  const position = positionInput(b.position);

  const rows = h('div');
  const addInput = button('Add input', 'btn btn-small', () => {
    rows.append(inputRow({}, () => {}));
  });
  b.inputs.forEach((inp) => rows.append(inputRow(inp, () => {})));

  // The Release preset is only a shortcut that fills the form. The button it
  // makes is an ordinary one: an asked input "version" and the admin's role. The
  // admin still picks the workflow and the ref.
  const releasePreset = button('Release preset', 'btn btn-small', () => {
    label.value = 'Release';
    role.value = 'admin';
    rows.replaceChildren(inputRow({ name: 'version', ask: true, label: 'Version', pattern: 'v?[0-9]+\\.[0-9]+\\.[0-9]+' }, () => {}));
  });

  openDialog({
    title: existing ? 'Edit ' + b.label : 'Add a button to ' + app.name,
    submitLabel: existing ? 'Save' : 'Add button',
    body: [
      h('div', { class: 'toolbar' }, releasePreset,
        h('span', { class: 'sub' }, 'Fills in a release button: it asks for the version when pressed. Then pick the release workflow and the ref.')),
      field('Label', label, 'What is written on the button, such as Deploy staging.'),
      field('Workflow file', workflow, 'Pick one of the repository\'s workflows, or type the file name. It must have on: workflow_dispatch.'),
      list,
      field('Ref', ref, 'The branch or tag to run on, such as main. An operator cannot change it.'),
      field('Who may press it', role),
      h('label', { class: 'check' }, strong, 'Strong confirm: the app name must be typed (for production)'),
      h('label', { class: 'check' }, gated, 'Gated: refuse the press when the security summary is missing, stale or has critical findings'),
      field('Position', position, 'Optional: lower comes first.'),
      h('div', { class: 'cmd-label-plain' }, 'Inputs'),
      h('p', { class: 'sub' }, 'Fixed inputs are sent as they are. An asked input is typed by the person who presses, and must match its pattern as a whole. The tool adds request_id itself.'),
      rows,
      h('div', { class: 'toolbar' }, addInput),
    ],
    onSubmit: async () => {
      const req = {
        label: label.value, workflow: workflow.value, ref: ref.value,
        role: role.value, strong_confirm: strong.checked, gated: gated.checked,
        inputs: Array.from(rows.children).map((row) => row.read()),
      };
      if (position.value !== '') req.position = Number(position.value);
      const r = await api('POST', existing ? '/api/buttons/' + existing.id : '/api/apps/' + app.id + '/buttons', req);
      if (!r.ok) return r.data.error;
      route();
      if (r.data.warnings && r.data.warnings.length > 0) warningsDialog(r.data.warnings);
      return null;
    },
  });
}

// The warnings after a save: not errors, the button is saved.
function warningsDialog(warnings) {
  openDialog({
    title: 'Saved, but check the workflow',
    submitLabel: 'Close',
    body: [h('p', {}, 'The button is saved. The tool looked at the workflow file and found:'), warnings.map((w) => h('p', {}, w))],
    onSubmit: async () => null,
  });
}

function removeButtonDialog(b) {
  openDialog({
    title: 'Remove ' + b.label + '?',
    submitLabel: 'Remove button',
    danger: true,
    body: [h('p', {}, 'The button disappears. Its earlier presses stay in History. Nothing changes on GitHub.')],
    onSubmit: async () => {
      const message = await submitting('POST', '/api/buttons/' + b.id + '/delete');
      if (!message) route();
      return message;
    },
  });
}

// The App page: the last 20 runs of the repository, narrowed by workflow and
// branch. The filters are the API's own parameters, sent to GitHub through the
// server.
async function appPage(container, idText) {
  const id = encodeURIComponent(idText || '');
  let workflow = '';
  let branch = '';

  const flowSelect = h('select', { class: 'input' });
  const branchInput = input({ type: 'text', placeholder: 'any branch', autocomplete: 'off', autocapitalize: 'none', spellcheck: 'false' });
  const body = h('tbody');
  const status = h('div');
  const buttonsBox = h('div');
  const releasesBox = h('div');
  const versionsBox = h('div');
  let seconds = 10;
  let drawnWorkflows = null;
  let drawnButtons = null;
  let drawnReleases = null;
  let workflows = [];

  // The buttons of this app, with their last press. Like the workflow list, the
  // table is only rebuilt when something in it changed, so a refresh does not
  // close a menu somebody has open.
  function drawButtons(data) {
    const key = JSON.stringify([data.buttons, data.workflows]);
    if (key === drawnButtons) return;
    drawnButtons = key;
    workflows = data.workflows;
    const app = data.app;
    const rows = data.buttons.map((b) => h('tr', {},
      h('td', { class: 'name' }, b.label, b.strong_confirm ? h('span', { class: 'tag' }, 'name to confirm') : null,
        b.gated ? h('span', { class: 'tag' }, 'gated') : null),
      h('td', {}, b.workflow),
      h('td', {}, b.ref),
      h('td', {}, b.role),
      h('td', { class: 'wrap sub' }, inputsText(b)),
      h('td', { class: 'wrap' }, lastPress(b.last)),
      h('td', { class: 'col-act' },
        b.can_press ? button('Run…', 'btn btn-small', () => pressDialog(app, b)) : null,
        isAdmin() ? rowMenu([
          { label: 'Edit…', run: () => buttonDialog(app, workflows, b) },
          { label: 'Remove…', danger: true, run: () => removeButtonDialog(b) },
        ]) : null)));
    buttonsBox.replaceChildren(
      sectionHead('Buttons', 'Each one starts a workflow of this repository. Every press asks for a confirmation first.',
        isAdmin() ? button('Add button', 'btn btn-primary', () => buttonDialog(app, workflows, null)) : null),
      data.buttons.length === 0
        ? emptyText(isAdmin() ? 'No buttons yet.' : 'No buttons yet. An admin makes them.')
        : h('table', {},
          h('thead', {}, h('tr', {}, th('Button'), th('Workflow'), th('Ref'), th('Who'), th('Inputs'), th('Last press'), th('', 'col-act'))),
          h('tbody', {}, rows)));
  }

  // The releases, newest first. Everything in them is GitHub's text, shown as
  // text; the only links are the release page (github.com only) and the
  // downloads of this tool.
  function drawReleases(data) {
    const key = JSON.stringify([data.releases, data.releases_error]);
    if (key === drawnReleases) return;
    drawnReleases = key;
    const app = data.app;
    releasesBox.replaceChildren(
      sectionHead('Releases', 'The newest published releases and their files. A download is sent straight from GitHub.'),
      data.releases_error ? h('div', { class: 'form-error' }, data.releases_error) : null,
      !data.releases_error && data.releases.length === 0 ? emptyText('No releases yet.') : null,
      data.releases.map((r) => h('div', { class: 'release' },
        h('div', { class: 'run-line' },
          h('span', { class: 'run-name' }, r.tag),
          r.name && r.name !== r.tag ? h('span', {}, r.name) : null,
          r.prerelease ? h('span', { class: 'tag' }, 'pre-release') : null,
          h('span', { class: 'run-meta' }, ago(r.published_at)),
          ghLink(r.url, 'GitHub ↗', 'run-meta')),
        r.notes ? h('div', { class: 'release-notes' }, r.notes) : null,
        r.assets.map((a) => h('div', { class: 'run-line' },
          downloadLink(app, a),
          h('span', { class: 'run-meta' }, fileSize(a.size)),
          a.sha256 ? h('span', { class: 'run-meta digest' }, 'SHA-256 ' + a.sha256) : null)))));
  }

  // "Where it runs" and the "Commit trail" (FN8), from the server's own route.
  // Everything in it is text, and a link only if it is on github.com (ghLink).
  // There is nothing in these sections to keep open, so they are redrawn each time.
  function drawVersions(v) {
    const where = sectionHead('Where it runs',
      'The last successful deploy of each environment, read from the last 100 runs of the repository. An environment with no successful deploy among them does not show.');
    if (!v.ok) {
      versionsBox.replaceChildren(where, h('div', { class: 'form-error' }, v.data.error));
      return;
    }
    const d = v.data;
    const unknown = d.unknown_deploys === 1 ? '1 deploy run with an unknown environment' : d.unknown_deploys + ' deploy runs with an unknown environment';
    versionsBox.replaceChildren(
      where,
      h('div', { class: 'run-line' }, h('span', { class: 'run-meta' }, 'Latest release'), h('span', { class: 'run-name' }, d.latest_release || 'none')),
      d.releases_error ? h('div', { class: 'run-meta' }, 'Releases could not be read, so "behind" is not shown: ' + d.releases_error) : null,
      d.environments.length === 0 ? emptyText('No successful deploy among the last 100 runs.') : null,
      d.environments.map((e) => h('div', { class: 'run-line' },
        h('span', { class: 'run-name' }, e.name),
        h('span', {}, e.version),
        e.behind > 0 ? h('span', { class: 'tag' }, e.behind + ' behind') : null,
        e.short ? ghLink(e.commit_url, e.short, 'sha') : null,
        ghLink(e.run_url, ago(e.ran_at), 'run-meta'))),
      d.unknown_deploys > 0 ? h('div', { class: 'run-meta' }, unknown) : null,
      sectionHead('Commit trail', 'The last 10 commits of the default branch that have runs, with the runs of each one in pipeline order.'),
      d.trail.length === 0 ? emptyText('No runs of the default branch yet.') : null,
      d.trail.map((row) => h('div', { class: 'run-line' },
        ghLink(row.url, row.short, 'sha'),
        row.steps.map((s, i) => [
          i > 0 ? h('span', { class: 'run-meta' }, ' → ') : null,
          ghLink(s.run_url, s.label + ' ' + jobMark(s), 'step' + (jobMark(s) === '✗' ? ' step-failed' : '')),
        ]))));
  }

  function address() {
    let url = '/api/apps/' + id + '/runs?';
    if (workflow) url += 'workflow=' + encodeURIComponent(workflow) + '&';
    if (branch) url += 'branch=' + encodeURIComponent(branch);
    return url;
  }

  // Returns the answer, or null when it was an error (which is shown).
  async function load() {
    const [r, versions] = await Promise.all([api('GET', address()), api('GET', '/api/apps/' + id + '/versions')]);
    if (!r.ok) {
      status.replaceChildren(notice(r.data.error));
      return null;
    }
    status.replaceChildren();
    seconds = r.data.refresh_seconds || 10;
    drawButtons(r.data);
    drawVersions(versions);
    drawReleases(r.data);

    // The workflow list is only rebuilt when it changed, so a refresh does not
    // close the menu somebody has open.
    const key = JSON.stringify(r.data.workflows);
    if (key !== drawnWorkflows) {
      drawnWorkflows = key;
      flowSelect.replaceChildren(h('option', { value: '' }, 'All workflows'),
        ...r.data.workflows.map((w) => h('option', { value: String(w.id) }, w.name)));
      flowSelect.value = workflow;
    }

    body.replaceChildren(...r.data.runs.map((run) => {
      const state = runState(run);
      return h('tr', {},
        h('td', { class: 'name' }, run.name || 'workflow'),
        h('td', { class: 'wrap' }, run.display_title || '', failureBlock(run)),
        h('td', {}, dot(state.kind), state.text),
        h('td', {}, run.head_branch || ''),
        h('td', { class: 'num sub' }, ago(run.created_at)),
        h('td', { class: 'col-act' }, ghLink(run.html_url, 'GitHub ↗')));
    }));
    if (r.data.runs.length === 0) status.replaceChildren(emptyText('No runs match.'));
    return r.data;
  }

  const first = await load();
  if (!first) {
    container.replaceChildren(pageHead('App'), status, h('p', {}, h('a', { href: '#/apps' }, '← All apps')));
    return;
  }

  flowSelect.addEventListener('change', () => { workflow = flowSelect.value; load(); });
  const filterForm = h('form', { class: 'filters' },
    field('Workflow', flowSelect),
    field('Branch', branchInput),
    h('button', { class: 'btn', type: 'submit' }, 'Filter'));
  filterForm.addEventListener('submit', (event) => {
    event.preventDefault();
    branch = branchInput.value.trim();
    load();
  });

  container.replaceChildren(
    pageHead(first.app.name, null, h('a', { href: '#/apps', class: 'btn' }, '← All apps'), ghLink(first.app.url, first.app.owner + '/' + first.app.repo, 'btn')),
    buttonsBox,
    versionsBox,
    releasesBox,
    sectionHead('Runs', 'The last 20 runs of the repository.'),
    filterForm,
    status,
    h('table', {},
      h('thead', {}, h('tr', {}, th('Workflow'), th('Run'), th('Status'), th('Branch'), th('Started'), th('', 'col-act'))),
      body));
  return {
    refresh: async () => {
      await load();
      if (isAdmin()) showBanner();
      return seconds;
    },
  };
}

// The banner for admins: GitHub tokens that expire within 14 days, or already
// have. The server remembers the expiry GitHub last sent for each token, and
// says which ones are close.
async function showBanner() {
  const area = document.getElementById('banner');
  if (!me || !isAdmin()) {
    area.replaceChildren();
    return;
  }
  const r = await api('GET', '/api/github/alerts');
  if (!r.ok || !me) return;
  area.replaceChildren(...r.data.alerts.map((a) => {
    const when = a.expires_at ? new Date(a.expires_at * 1000).toLocaleDateString() : a.expires;
    const text = a.expired
      ? 'The GitHub token of ' + a.login + ' expired on ' + when + '. '
      : 'The GitHub token of ' + a.login + ' expires on ' + when + '. ';
    return h('div', { class: 'notice' }, text, h('a', { href: '#/settings' }, 'Replace it in Settings.'));
  }));
}

// The Security page: one table, an app on each row and a scan tool in each
// column. The summaries change once a night, so the page is read when it is
// opened and has no refresh timer. Every text in a cell comes from GitHub (a
// summary is data) and goes in as text.
const SECURITY_TOOLS = {
  'gitleaks': 'Secrets (gitleaks)',
  'trivy-fs': 'Dependencies (trivy fs)',
  'trivy-image': 'Image (trivy image)',
  'android-lint': 'Android lint',
};

function securityCell(cell) {
  if (cell.state === 'none') {
    return h('td', { class: 'sub', title: 'no summary yet' }, '—');
  }
  if (cell.state === 'refused' || cell.state === 'error') {
    return h('td', { class: 'wrap' },
      h('div', { class: 'sec-problem' }, (cell.state === 'refused' ? 'Refused: ' : '') + cell.message));
  }
  const details = [cell.target, cell.commit ? 'commit ' + cell.commit : '', 'low ' + cell.low].filter(Boolean).join(' · ');
  return h('td', { class: 'sec-cell' + (cell.stale ? ' stale' : ''), title: details },
    h('div', { class: 'sec-counts' }, 'C' + cell.critical + ' H' + cell.high + ' M' + cell.medium),
    h('div', { class: 'run-meta' },
      'ignored ' + cell.ignored + (cell.ignored_expiring_7d > 0 ? ' (' + cell.ignored_expiring_7d + ' expiring)' : '')),
    h('div', { class: 'run-meta sec-age' },
      ago(cell.scanned_at),
      cell.stale ? h('span', { class: 'stale-mark', title: 'older than 8 days: the nightly scan did not run' }, 'stale') : null),
    cell.branch ? h('div', { class: 'run-meta' }, cell.branch) : null);
}

async function securityPage(container) {
  const r = await api('GET', '/api/security');
  if (!r.ok) {
    container.replaceChildren(pageHead('Security'), notice(r.data.error));
    return;
  }
  const { tools, apps } = r.data;
  container.replaceChildren(
    pageHead('Security',
      'The newest scan summary of each app and tool: critical, high and medium findings, how many are ignored, and how old the scan is. Older than 8 days is marked stale.'),
    apps.length === 0
      ? emptyText('No apps yet.')
      : h('table', {},
        h('thead', {}, h('tr', {}, th('App'), tools.map((t) => th(SECURITY_TOOLS[t] || t)))),
        h('tbody', {}, apps.map((app) => h('tr', {},
          h('td', { class: 'name' }, h('a', { href: '#/apps/' + app.id }, app.name)),
          tools.map((t) => securityCell(app.cells[t])))))));
}

// The Secrets page (admins): the names of each app's GitHub Actions secrets and
// their age. GitHub never returns a value and this tool cannot read or set one.
// Read when the page is opened, no refresh timer. Names come from GitHub and go
// in as text.
function secretRows(app) {
  const name = h('td', { class: 'name' }, h('a', { href: '#/apps/' + app.id }, app.name));
  if (app.state === 'error') {
    return [h('tr', {}, name, h('td', { class: 'wrap', colspan: '2' }, h('div', { class: 'sec-problem' }, app.message)))];
  }
  if (app.secrets.length === 0) {
    return [h('tr', {}, name, h('td', { class: 'sub', colspan: '2' }, 'no secrets'))];
  }
  const rows = app.secrets.map((s, i) => {
    const days = Math.max(0, Math.floor((Date.now() - Date.parse(s.updated_at)) / 86400000));
    return h('tr', { class: s.old ? 'secret-old' : null },
      i === 0 ? name : h('td', {}),
      h('td', {}, s.name),
      h('td', { class: 'num', title: s.updated_at }, days + ' d ago',
        s.old ? h('span', { class: 'stale-mark', title: 'not changed for more than 180 days' }, 'old') : null));
  });
  if (app.total > app.secrets.length) {
    rows.push(h('tr', {}, h('td', {}), h('td', { class: 'sub', colspan: '2' }, 'first ' + app.secrets.length + ' of ' + app.total)));
  }
  return rows;
}

async function secretsPage(container) {
  const r = await api('GET', '/api/secrets');
  if (!r.ok) {
    container.replaceChildren(pageHead('Secrets'), notice(r.data.error));
    return;
  }
  const { apps } = r.data;
  container.replaceChildren(
    pageHead('Secrets',
      'Names and dates only: GitHub never returns secret values, and this tool cannot read or set them. Older than 180 days is marked old.'),
    apps.length === 0
      ? emptyText('No apps yet.')
      : h('table', {},
        h('thead', {}, h('tr', {}, th('App'), th('Secret'), th('Age'))),
        h('tbody', {}, apps.map(secretRows))));
}

// The Compliance page (FN9): which workflows of the shared pipelines repository
// each app calls, and whether each call is pinned to the newest release. Read
// when opened, with no refresh timer. The workflow text and the tag comments
// come from GitHub and go in as text.
function complianceCall(call) {
  const pin = call.pinned ? call.ref.slice(0, 7) : call.ref;
  let mark = h('span', { class: 'sub' }, 'pinned');
  if (call.state === 'current') mark = h('span', { class: 'pipe-ok' }, '✓ current');
  if (call.state === 'behind') mark = h('span', { class: 'pipe-warn' }, 'behind' + (call.latest_tag ? ': latest is ' + call.latest_tag : ''));
  if (call.state === 'not-pinned') mark = h('span', { class: 'pipe-warn', title: 'A tag or branch can move. Pin the commit sha.' }, 'not pinned');
  return h('div', { class: 'pipe-call', title: call.workflow },
    h('span', { class: 'sha' }, call.file + ' @' + pin), call.tag ? ' (' + call.tag + ')' : null, ' ', mark,
    h('span', { class: 'run-meta' }, ' in ' + call.workflow.split('/').pop()));
}

async function compliancePage(container) {
  const r = await api('GET', '/api/compliance');
  if (!r.ok) {
    container.replaceChildren(pageHead('Compliance'), notice(r.data.error));
    return;
  }
  const { apps, pipelines, latest_tag, latest_error } = r.data;
  let latest = null;
  if (latest_error) latest = notice('The latest ' + pipelines + ' release could not be read: ' + latest_error);
  else if (latest_tag) latest = h('p', {}, 'Latest ' + pipelines + ' release: ', h('strong', {}, latest_tag));

  function row(app) {
    let calls;
    if (app.error) calls = h('div', { class: 'sec-problem' }, app.error);
    else if (app.calls.length === 0) calls = h('span', { class: 'sub' }, 'no calls to ' + pipelines);
    else calls = app.calls.map(complianceCall);
    return h('tr', {},
      h('td', { class: 'name' }, h('a', { href: '#/apps/' + app.id }, app.name)),
      h('td', { class: 'wrap' }, calls),
      h('td', { class: 'wrap' }, app.flagged ? h('span', { class: 'pipe-warn' }, '⚠ ' + app.flag) : (app.error ? '—' : '✓')));
  }

  container.replaceChildren(
    pageHead('Compliance',
      'The ' + pipelines + ' workflows each app calls, found in its workflow files, and whether each is pinned to the newest release. An app that does not call security.yml is flagged.'),
    latest,
    apps.length === 0
      ? emptyText('No apps yet.')
      : h('table', {},
        h('thead', {}, h('tr', {}, th('App'), th('Calls to pipelines'), th('Status'))),
        h('tbody', {}, apps.map(row))));
}

// What History's "What" column says for each action the server writes. An
// action that is not here is shown as it is written.
const ACTION_TEXT = {
  'login': 'Login',
  'logout': 'Logout',
  'totp.enable': 'Set up authenticator',
  'totp.reset': 'Reset own authenticator',
  'unauthenticated': 'Request without a login',
  'view': 'View',
  'users.manage': 'Manage users',
  'github.manage': 'Manage GitHub accounts and apps',
  'github.account.add': 'Add GitHub account',
  'github.account.remove': 'Remove GitHub account',
  'github.token.set': 'Set GitHub token',
  'github.token.test': 'Test GitHub token',
  'app.add': 'Add app',
  'app.change': 'Change app',
  'app.remove': 'Remove app',
  'button.add': 'Add button',
  'button.change': 'Change button',
  'button.remove': 'Remove button',
  'button.press': 'Press button',
  'button.run': 'Run of a button press',
  'button.gate.refused': 'Security gate refused a press',
  'button.gate.override': 'Override the security gate',
  'release.download': 'Download release file',
  'user.create': 'Create user',
  'user.role': 'Change role',
  'user.password.reset': 'Reset password',
  'user.totp.reset': 'Reset authenticator',
  'user.disable': 'Disable user',
  'user.enable': 'Enable user',
  'password.change': 'Change own password',
  'sessions.revoke_others': 'Sign out other sessions',
  'settings.links': 'Other dashboards changed',
};
const RESULT_CLASS = { ok: 'st-ok', refused: 'st-refused', failed: 'st-failed' };

// The detail of a History line. The line that says which run a press led to
// carries its address (written by the server, taken from GitHub's answer), and
// it becomes a link only if it is on github.com.
function detailCell(e) {
  const found = e.action === 'button.run' ? /https:\/\/github\.com\/\S+/.exec(e.detail) : null;
  if (!found) return e.detail;
  return [e.detail.slice(0, found.index), ghLink(found[0], found[0]), e.detail.slice(found.index + found[0].length)];
}

// kit:begin account — from otherDashboard/kit (OD-36): edit it there, then run kitcheck -sync
// The pages for the accounts: History, Users and Profile. Each tool keeps its
// own words for them (ROLE_HELP, ACTION_TEXT, RESULT_CLASS, detailCell).
function notice(text) {
  return h('div', { class: 'notice' }, text);
}

function when(unixSeconds) {
  return unixSeconds ? new Date(unixSeconds * 1000).toLocaleString() : '—';
}

// History: who did what, newest first, 50 at a time.
async function historyPage(container) {
  const body = h('tbody');
  const more = button('Load more', 'btn', () => load());
  more.hidden = true;
  const status = h('div');
  let before = 0;

  container.replaceChildren(
    pageHead('History', 'Who did what, and how it ended. Refused attempts are here too.'),
    status,
    h('table', {},
      h('thead', {}, h('tr', {}, th('When'), th('Who'), th('What'), th('Target'), th('Result'), th('Details'))),
      body),
    h('div', { class: 'toolbar' }, more));

  async function load() {
    more.disabled = true;
    const r = await api('GET', '/api/history?limit=50' + (before ? '&before=' + before : ''));
    more.disabled = false;
    if (!r.ok) {
      status.replaceChildren(notice(r.data.error));
      return;
    }
    status.replaceChildren();
    for (const e of r.data.events) {
      body.append(h('tr', {},
        h('td', { class: 'num' }, when(e.at)),
        h('td', { title: e.ip || null }, e.username || h('span', { class: 'sub' }, 'not logged in')),
        h('td', {}, ACTION_TEXT[e.action] || e.action),
        h('td', {}, e.target),
        h('td', {}, h('span', { class: RESULT_CLASS[e.result] || '' }, e.result)),
        h('td', { class: 'wrap sub' }, detailCell(e))));
      before = e.id;
    }
    more.hidden = !r.data.more;
    if (body.children.length === 0) status.replaceChildren(emptyText('Nothing has happened yet.'));
  }
  await load();
}

const ROLES = ['viewer', 'operator', 'admin'];

function roleSelect(current) {
  return h('select', { class: 'input' },
    ROLES.map((role) => h('option', { value: role, selected: role === current }, role + ' — ' + ROLE_HELP[role])));
}

async function usersPage(container) {
  const r = await api('GET', '/api/users');
  if (!r.ok) {
    container.replaceChildren(pageHead('Users'), notice(r.data.error));
    return;
  }
  const users = r.data.users;

  // Nobody changes their own account here: the server refuses it as well, and
  // the menu is simply not offered for the row of the person looking.
  const rows = users.map((u) => {
    const isMe = u.id === me.id;
    const base = '/api/users/' + u.id;
    return h('tr', {},
      h('td', { class: 'name' }, u.username, isMe ? h('span', { class: 'tag' }, 'you') : null),
      h('td', {}, u.role),
      h('td', {}, dot(u.disabled ? 'off' : 'ok'), u.disabled ? 'Disabled' : 'Active'),
      h('td', { class: 'sub' }, u.totp_enabled ? 'Enabled' : 'Not set up'),
      h('td', { class: 'num sub' }, when(u.created_at)),
      h('td', { class: 'col-act' }, isMe ? null : rowMenu([
        { label: 'Change role…', run: () => changeRoleDialog(u) },
        { label: 'Reset password…', run: () => resetPasswordDialog(u) },
        { label: 'Reset OTP…', run: () => resetOTPDialog(u) },
        u.disabled
          ? { label: 'Enable', run: async () => { await api('POST', base + '/enable'); route(); } }
          : { label: 'Disable…', danger: true, run: () => disableDialog(u) },
      ])));
  });

  container.replaceChildren(
    pageHead('Users', 'The people who can log in, and what each may do.',
      button('Create user', 'btn btn-primary', createUserDialog)),
    h('table', {},
      h('thead', {}, h('tr', {}, th('Name'), th('Role'), th('Status'), th('OTP'), th('Created'), th('', 'col-act'))),
      h('tbody', {}, rows)));
}

function createUserDialog() {
  const name = input({ type: 'text', autocomplete: 'off', autocapitalize: 'none', spellcheck: 'false', required: '' });
  const password = input({ type: 'password', autocomplete: 'new-password', required: '' });
  const role = roleSelect('viewer');
  openDialog({
    title: 'Create user',
    submitLabel: 'Create',
    body: [
      field('Username', name, 'Lowercase letters, digits, dot, dash or underscore.'),
      field('Password', password, 'At least 10 characters. Tell them to change it on their Profile page. They set up an authenticator app at their first login.'),
      field('Role', role),
    ],
    onSubmit: async () => {
      const message = await submitting('POST', '/api/users', { username: name.value, password: password.value, role: role.value });
      if (!message) route();
      return message;
    },
  });
}

function changeRoleDialog(u) {
  const role = roleSelect(u.role);
  openDialog({
    title: 'Change role of ' + u.username,
    submitLabel: 'Change role',
    body: [field('Role', role)],
    onSubmit: async () => {
      const message = await submitting('POST', '/api/users/' + u.id + '/role', { role: role.value });
      if (!message) route();
      return message;
    },
  });
}

function resetPasswordDialog(u) {
  const password = input({ type: 'password', autocomplete: 'new-password', required: '' });
  openDialog({
    title: 'Reset the password of ' + u.username,
    submitLabel: 'Reset password',
    body: [
      h('p', {}, 'They are signed out everywhere at once, and log in with the new password.'),
      field('New password', password, 'At least 10 characters.'),
    ],
    onSubmit: async () => {
      const message = await submitting('POST', '/api/users/' + u.id + '/password', { password: password.value });
      if (!message) route();
      return message;
    },
  });
}

function resetOTPDialog(u) {
  openDialog({
    title: 'Reset authenticator for ' + u.username + '?',
    submitLabel: 'Reset OTP',
    danger: true,
    body: [h('p', {}, 'They are signed out everywhere at once and must set up a new authenticator app on their next login.')],
    onSubmit: async () => {
      const message = await submitting('POST', '/api/users/' + u.id + '/totp-reset');
      if (!message) route();
      return message;
    },
  });
}

function disableDialog(u) {
  openDialog({
    title: 'Disable ' + u.username + '?',
    submitLabel: 'Disable',
    danger: true,
    body: [h('p', {}, 'They are signed out at once and cannot log in until you enable them again. Their History stays.')],
    onSubmit: async () => {
      const message = await submitting('POST', '/api/users/' + u.id + '/disable');
      if (!message) route();
      return message;
    },
  });
}

async function profilePage(container) {
  const r = await api('GET', '/api/me/sessions');
  const sessions = r.ok ? r.data.sessions : [];

  const others = sessions.filter((s) => !s.current).length;
  const signOutOthers = button('Sign out everywhere else', 'btn', async () => {
    signOutOthers.disabled = true;
    await api('POST', '/api/me/sessions/revoke-others');
    route();
  });
  signOutOthers.disabled = others === 0;

  container.replaceChildren(
    pageHead('Profile'),
    h('dl', { class: 'facts' },
      h('dt', {}, 'Username'), h('dd', {}, me.username),
      h('dt', {}, 'Role'), h('dd', {}, me.role, h('span', { class: 'sub' }, ' — ' + ROLE_HELP[me.role])),
      h('dt', {}, 'Password'), h('dd', {}, button('Change password…', 'btn btn-small', changePasswordDialog)),
      h('dt', {}, 'Two-factor authentication'), h('dd', {},
        me.totp_enabled ? 'Enabled (TOTP)' : 'Not set up',
        me.totp_enabled ? button('Reset authenticator…', 'btn btn-small', resetMyTOTPDialog) : null)),
    sectionHead('Sessions', 'Where you are logged in. A session ends after seven days.', signOutOthers),
    r.ok
      ? h('table', {},
        h('thead', {}, h('tr', {}, th('Signed in'), th('Last used'), th('From'), th('Browser'))),
        h('tbody', {}, sessions.map((s) => h('tr', {},
          h('td', { class: 'num' }, when(s.created_at), s.current ? h('span', { class: 'tag' }, 'this one') : null),
          h('td', { class: 'num' }, when(s.last_used_at)),
          h('td', {}, s.ip),
          h('td', { class: 'wrap sub', title: s.user_agent }, s.user_agent.slice(0, 60))))))
      : notice(r.data.error));
}

function changePasswordDialog() {
  const current = input({ type: 'password', autocomplete: 'current-password', required: '' });
  const next = input({ type: 'password', autocomplete: 'new-password', required: '' });
  const again = input({ type: 'password', autocomplete: 'new-password', required: '' });
  openDialog({
    title: 'Change your password',
    submitLabel: 'Change password',
    body: [
      field('Current password', current),
      field('New password', next, 'At least 10 characters. Your other sessions are signed out.'),
      field('New password again', again),
    ],
    onSubmit: async () => {
      if (next.value !== again.value) return 'The two new passwords are not the same.';
      const message = await submitting('POST', '/api/me/password', { current: current.value, new: next.value });
      if (!message) route();
      return message;
    },
  });
}

function resetMyTOTPDialog() {
  const password = input({ type: 'password', autocomplete: 'current-password', required: '' });
  const code = codeInput();
  openDialog({
    title: 'Reset your authenticator',
    submitLabel: 'Reset authenticator',
    danger: true,
    body: [
      h('p', {}, 'This signs you out everywhere and clears your current authenticator key. You will set up a new authenticator on your next login.'),
      field('Current password', password),
      field('Current one-time code', code, 'Enter the 6-digit code from your current authenticator app.'),
    ],
    onSubmit: async () => {
      const message = await submitting('POST', '/api/me/totp/reset', { password: password.value, code: code.value });
      if (!message) showLogin('Your authenticator was reset. Log in to set up a new one.');
      return message;
    },
  });
}
// kit:end account

const ROLE_HELP = {
  viewer: 'Can look at everything, and change nothing.',
  operator: 'Can also press the buttons made for operators.',
  admin: 'Can do everything, including managing users.',
};

// Settings (admin): the GitHub accounts with their tokens, and the apps. The
// tokens are write-only: this page can set one, replace it or test it, and never
// shows it. Every handler it calls is behind ActionManageGitHub on the server.

function expiryText(a) {
  if (!a.expires) return '—';
  if (!a.expires_at) return a.expires; // GitHub's text, in a format we do not read
  const days = Math.ceil((a.expires_at * 1000 - Date.now()) / 86400000);
  const date = new Date(a.expires_at * 1000).toLocaleDateString();
  return days < 0 ? date + ' (expired)' : date + ' (in ' + days + ' days)';
}

function rateText(s) {
  if (!s.rate_known) return '—';
  return s.rate_remaining + ' of ' + s.rate_limit + ' left';
}

async function settingsPage(container) {
  const r = await api('GET', '/api/settings/github');
  if (!r.ok) {
    container.replaceChildren(pageHead('Settings'), notice(r.data.error));
    return;
  }
  const { accounts, apps } = r.data;

  const accountRows = accounts.map((a) => h('tr', {},
    h('td', { class: 'name' }, a.login),
    h('td', {}, a.token_set ? 'Set ' + when(a.token_set_at) : h('span', { class: 'st-refused' }, 'Not set')),
    h('td', {}, expiryText(a)),
    h('td', { class: 'sub' }, a.stats.requests + ' made, ' + a.stats.not_modified + ' not modified (304), ' + a.stats.from_memory + ' from memory'),
    h('td', { class: 'sub' }, rateText(a.stats)),
    h('td', { class: 'col-act' }, rowMenu([
      { label: a.token_set ? 'Replace token…' : 'Set token…', run: () => tokenDialog(a) },
      a.token_set ? { label: 'Test token', run: () => testTokenDialog(a) } : null,
      { label: 'Remove…', danger: true, run: () => removeAccountDialog(a) },
    ]))));

  const appRows = apps.map((app) => h('tr', {},
    h('td', { class: 'num' }, String(app.position)),
    h('td', { class: 'name' }, app.name),
    h('td', {}, ghLink('https://github.com/' + encodeURIComponent(app.owner) + '/' + encodeURIComponent(app.repo), app.owner + '/' + app.repo)),
    h('td', { class: 'col-act' }, rowMenu([
      { label: 'Edit…', run: () => editAppDialog(app) },
      { label: 'Remove…', danger: true, run: () => removeAppDialog(app) },
    ]))));

  container.replaceChildren(
    pageHead('Settings', 'The GitHub accounts this tool reads as, and the apps it shows.'),
    sectionHead('GitHub accounts', 'One account for each owner of a repository, with its own token. Tokens are written to a file on the server and are never shown again.',
      button('Add account', 'btn btn-primary', addAccountDialog)),
    accounts.length === 0
      ? emptyText('No GitHub account yet.')
      : h('table', {},
        h('thead', {}, h('tr', {}, th('Account'), th('Token'), th('Expires'), th('Calls to GitHub'), th('Rate limit'), th('', 'col-act'))),
        h('tbody', {}, accountRows)),
    h('p', { class: 'sub' }, 'The expiry is known after a call with a token that expires. The calls are counted since the server started.'),
    sectionHead('Apps', 'An app is one repository. Lower positions come first.',
      button('Add app', 'btn btn-primary', addAppDialog)),
    apps.length === 0
      ? emptyText('No apps yet.')
      : h('table', {},
        h('thead', {}, h('tr', {}, th('Position'), th('Name'), th('Repository'), th('', 'col-act'))),
        h('tbody', {}, appRows)),
    h('h2', {}, 'Other dashboards'),
    otherDashboardsForm());
}

// One address for each other dashboard (OD-34). Every key is sent each time,
// because the server refuses a body that misses one.
function otherDashboardsForm() {
  const links = (me && me.links) || {};
  const inputs = OTHER_DASHBOARDS.map(([key]) =>
    input({ type: 'url', placeholder: 'https://…', value: links[key] || '' }));
  const message = h('div', { role: 'status' });
  const save = h('button', { class: 'btn btn-primary', type: 'submit' }, 'Save');

  const form = h('form', {},
    OTHER_DASHBOARDS.map(([, label], i) => field(label + ' address', inputs[i])),
    h('p', { class: 'sub' }, 'Only https:// addresses. An empty field hides that link for everybody.'),
    message,
    h('p', {}, save));
  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    const body = {};
    OTHER_DASHBOARDS.forEach(([key], i) => { body[key] = inputs[i].value; });
    save.disabled = true;
    const result = await api('POST', '/api/settings/links', body);
    save.disabled = false;
    if (!result.ok) {
      message.className = 'form-error';
      message.textContent = result.data.error;
      return;
    }
    me.links = {};
    for (const [key, value] of Object.entries(result.data)) {
      if (value) me.links[key] = value;
    }
    // renderNav(), not route(): route() would redraw this page and wipe the message below.
    renderNav();
    message.className = 'st-ok';
    message.textContent = 'Saved.';
  });
  return form;
}

function addAccountDialog() {
  const login = input({ type: 'text', autocomplete: 'off', autocapitalize: 'none', spellcheck: 'false', required: '' });
  openDialog({
    title: 'Add a GitHub account',
    submitLabel: 'Add account',
    body: [field('GitHub login', login, 'The user or organisation that owns the repositories, such as octocat. Set its token after.')],
    onSubmit: async () => {
      const message = await submitting('POST', '/api/github/accounts', { login: login.value });
      if (!message) route();
      return message;
    },
  });
}

function tokenDialog(a) {
  const token = input({ type: 'password', autocomplete: 'off', spellcheck: 'false', required: '' });
  openDialog({
    title: (a.token_set ? 'Replace' : 'Set') + ' the token of ' + a.login,
    submitLabel: 'Save token',
    body: [
      h('p', {}, 'Use a fine-grained personal access token whose resource owner is ' + a.login + ', limited to the repositories you add here, with Repository permissions: Actions (read and write), Contents (read) and Metadata (read).'),
      field('Token', token, 'It is saved on the server and cannot be read back. Use Test token afterwards.'),
    ],
    onSubmit: async () => {
      const message = await submitting('POST', '/api/github/accounts/' + a.id + '/token', { token: token.value });
      token.value = '';
      if (!message) route();
      return message;
    },
  });
}

// Asks GitHub, as the account, for each of its apps, and shows which ones the
// token can reach, when it expires, and how many calls are left.
async function testTokenDialog(a) {
  const r = await api('POST', '/api/github/accounts/' + a.id + '/test');
  if (!r.ok) {
    openDialog({ title: 'Test token', submitLabel: 'Close', body: [h('p', {}, r.data.error)], onSubmit: async () => null });
    return;
  }
  const account = r.data.account;
  const checks = r.data.checks;
  const body = [];
  if (checks.length === 0) {
    body.push(h('p', {}, 'No app uses this account yet. Adding an app checks its repository against GitHub.'));
  } else {
    body.push(h('table', {},
      h('thead', {}, h('tr', {}, th('App'), th('Repository'), th('Result'))),
      h('tbody', {}, checks.map((c) => h('tr', {},
        h('td', { class: 'name' }, c.name),
        h('td', {}, c.repo),
        h('td', { class: 'wrap' }, dot(c.reachable ? 'ok' : 'fail'), c.reachable ? 'Reachable' : c.message))))));
  }
  body.push(h('dl', { class: 'facts' },
    h('dt', {}, 'Token expires'), h('dd', {}, account.expires ? expiryText(account) : 'GitHub sent no expiry date'),
    h('dt', {}, 'Rate limit'), h('dd', {}, rateText(account.stats))));
  openDialog({
    title: 'Test token of ' + a.login,
    submitLabel: 'Close',
    body,
    onSubmit: async () => {
      route();
      return null;
    },
  });
}

function removeAccountDialog(a) {
  openDialog({
    title: 'Remove ' + a.login + '?',
    submitLabel: 'Remove account',
    danger: true,
    body: [h('p', {}, 'Its token file is deleted from the server. An account that an app still uses cannot be removed: remove those apps first.')],
    onSubmit: async () => {
      const message = await submitting('POST', '/api/github/accounts/' + a.id + '/delete');
      if (!message) route();
      return message;
    },
  });
}

function positionInput(value) {
  return input({ type: 'number', min: '0', max: '9999', step: '1', value: value == null ? null : String(value) });
}

function addAppDialog() {
  const repo = input({ type: 'text', placeholder: 'owner/repo', autocomplete: 'off', autocapitalize: 'none', spellcheck: 'false', required: '' });
  const name = input({ type: 'text', autocomplete: 'off', maxlength: '60' });
  const position = positionInput(null);
  openDialog({
    title: 'Add an app',
    submitLabel: 'Add app',
    body: [
      field('Repository', repo, 'As owner/repo. The owner must be a GitHub account added above. The repository is checked with GitHub now.'),
      field('Name', name, 'Optional: the repository name is used when empty.'),
      field('Position', position, 'Optional: a number, lower comes first. Empty puts it last.'),
    ],
    onSubmit: async () => {
      const req = { repo: repo.value, name: name.value };
      if (position.value !== '') req.position = Number(position.value);
      const message = await submitting('POST', '/api/apps', req);
      if (!message) route();
      return message;
    },
  });
}

function editAppDialog(app) {
  const name = input({ type: 'text', autocomplete: 'off', maxlength: '60', value: app.name, required: '' });
  const position = positionInput(app.position);
  openDialog({
    title: 'Edit ' + app.name,
    submitLabel: 'Save',
    body: [
      field('Name', name),
      field('Position', position, 'Lower comes first.'),
      h('p', { class: 'sub' }, 'The repository ' + app.owner + '/' + app.repo + ' cannot be changed: remove the app and add it again.'),
    ],
    onSubmit: async () => {
      const req = { name: name.value };
      if (position.value !== '') req.position = Number(position.value);
      const message = await submitting('POST', '/api/apps/' + app.id, req);
      if (!message) route();
      return message;
    },
  });
}

function removeAppDialog(app) {
  openDialog({
    title: 'Remove ' + app.name + '?',
    submitLabel: 'Remove app',
    danger: true,
    body: [h('p', {}, 'It disappears from the Overview. Nothing changes on GitHub.')],
    onSubmit: async () => {
      const message = await submitting('POST', '/api/apps/' + app.id + '/delete');
      if (!message) route();
      return message;
    },
  });
}

// ------------------------------------------------------------------- shell

const pages = [
  { id: 'apps', title: 'Apps', icon: ICON_APPS, render: appsPage },
  { id: 'security', title: 'Security', icon: ICON_SECURITY, render: securityPage },
  { id: 'compliance', title: 'Compliance', icon: ICON_COMPLIANCE, render: compliancePage },
  { id: 'secrets', title: 'Secrets', icon: ICON_SECRETS, render: secretsPage, adminOnly: true },
  { id: 'history', title: 'History', icon: ICON_HISTORY, render: historyPage },
  { id: 'users', title: 'Users', icon: ICON_USERS, render: usersPage, adminOnly: true },
  { id: 'settings', title: 'Settings', icon: ICON_SETTINGS, render: settingsPage, adminOnly: true },
  { id: 'profile', title: 'Profile', icon: ICON_PROFILE, render: profilePage, inMenu: true }, // reached from the user menu, not the nav
];

function visiblePages() {
  return pages.filter((p) => !p.adminOnly || isAdmin());
}

// The address is #/<page> or #/<page>/<what>: #/apps/3 is the App page of app 3,
// which is drawn by the same entry as the Overview.
function currentPage() {
  const [id, arg] = location.hash.replace(/^#\/?/, '').split('/');
  const page = visiblePages().find((p) => p.id === id) || pages[0];
  return { page, arg: page.id === 'apps' && id === 'apps' && arg ? arg : null };
}

let drawing = 0; // a page that finishes loading after another was opened must not draw

// The automatic refresh of a page that returned { refresh }. A new ticket is
// taken at every page change, which ends the previous loop.
let refreshTicket = 0;

function startRefresh(refresher, ticket) {
  let seconds = 10;
  let busy = false;
  async function tick() {
    if (ticket !== refreshTicket || !me) return;
    // Only while somebody looks: a hidden tab asks for nothing.
    if (document.visibilityState === 'visible' && !busy) {
      busy = true;
      try {
        seconds = (await refresher.refresh()) || seconds;
      } finally {
        busy = false;
      }
    }
    if (ticket === refreshTicket) setTimeout(tick, seconds * 1000);
  }
  setTimeout(tick, seconds * 1000);
}

// Pages draw into a spare element first and are swapped in when they are
// complete, so a reload (after a dialog) does not flash an empty page.
async function route() {
  if (!me) return;
  closeMenu();
  refreshTicket++;
  const { page, arg } = currentPage();
  // Every navigation passes here; an app's own page uses the title of Apps.
  document.title = page.title + ' · factory-node';
  nav.querySelectorAll('a').forEach((a) => a.classList.toggle('active', a.dataset.page === page.id));
  const ticket = ++drawing;
  const container = h('div');
  showBanner();
  const refresher = await (arg ? appPage(container, arg) : page.render(container));
  if (ticket === drawing && me) {
    view.replaceChildren(...container.childNodes);
    if (refresher && refresher.refresh) startRefresh(refresher, refreshTicket);
  }
}

// The nav is drawn again when the addresses of the other dashboards change.
// Those links have no data-page, so route() never marks them active.
function renderNav() {
  nav.replaceChildren(
    ...visiblePages().filter((p) => !p.inMenu).map((p) =>
      h('a', { href: '#/' + p.id, 'data-page': p.id }, icon(p.icon), p.title)),
    ...otherDashboardLinks());
  // Redrawing the links drops the active mark, so it is put back here, for
  // every caller (the Settings form redraws the nav after saving).
  const { page } = currentPage();
  nav.querySelectorAll('a').forEach((a) => a.classList.toggle('active', a.dataset.page === page.id));
}

function showApp() {
  document.body.classList.remove('logged-out');
  renderNav();
  document.getElementById('sidebar-foot').replaceChildren(userBlock());
  renderServerLine();
  route();
}

window.addEventListener('hashchange', route);

(async function start() {
  const r = await api('GET', '/api/me');
  if (r.ok) {
    me = r.data;
    showApp();
  } else {
    showLogin();
  }
})();
