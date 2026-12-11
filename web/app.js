'use strict';
(() => {
  // The session token arrives once in the URL fragment, is kept for this tab only, and is removed from the address bar.
  const TK = 'ae-token';
  const fromHash = new URLSearchParams(location.hash.slice(1)).get('token');
  if (fromHash) { sessionStorage.setItem(TK, fromHash); history.replaceState(null, '', location.pathname); }

  const $ = (s) => document.querySelector(s);
  // Builds DOM with textContent only, never innerHTML, so answers or form titles can never run as script.
  // Drops {{question}} at the cursor, with a space before it when it would otherwise touch the previous word or token.
  function insertAnswer(ta, title) {
    const i = ta.selectionStart, prev = i > 0 ? ta.value[i - 1] : '';
    ta.setRangeText((prev && !/\s/.test(prev) ? ' ' : '') + '{{' + title + '}}', i, ta.selectionEnd, 'end'); ta.focus();
  }
  // Long question titles (a whole consent paragraph, say) would stretch menus and buttons; show the start only.
  const shorten = (t, n = 80) => (t.length > n ? t.slice(0, n - 1).trimEnd() + '…' : t);
  // "Start from a saved email" + "Save as template", shown above the subject. Applying a template copies its
  // text into the boxes; it refuses if the template mentions a field this form does not have.
  function emailTemplatePicker(f, subject, body) {
    const known = new Set(f.questions.map((q) => q.title.toLowerCase()));
    const pick = h('select', { class: 'tplpick', 'aria-label': 'Start from a saved email' },
      h('option', { value: '' }, EMAIL_TEMPLATES.length ? 'Start from a saved email…' : 'No saved emails yet'),
      EMAIL_TEMPLATES.map((t) => h('option', { value: String(t.id) }, t.name)));
    pick.disabled = !EMAIL_TEMPLATES.length;
    const note = h('p', { class: 'err', role: 'alert', hidden: true });
    pick.addEventListener('change', () => {
      const t = EMAIL_TEMPLATES.find((x) => String(x.id) === pick.value); pick.value = ''; if (!t) return;
      const bad = [...new Set([...t.subject.matchAll(TOKEN_RE), ...t.body.matchAll(TOKEN_RE)].map((m) => m[1].trim()).filter((n) => !known.has(n.toLowerCase())))];
      if (bad.length) { note.textContent = '“' + t.name + '” uses ' + bad.map((n) => '{{' + n + '}}').join(', ') + ', which ' + (bad.length > 1 ? 'are not questions' : 'is not a question') + ' on this form. Edit the template or write the email here.'; note.hidden = false; return; }
      note.hidden = true;
      subject.value = t.subject; body.value = t.body;
      subject.dispatchEvent(new Event('input')); body.dispatchEvent(new Event('input'));
      toast('Filled in from “' + t.name + '”');
    });
    const save = h('button', { class: 'btn sm', type: 'button' }, 'Save as template');
    save.addEventListener('click', () => busy(save, 'Saving…', async () => {
      const name = (window.prompt('Name for this saved email:', '') || '').trim(); if (!name) return;
      try { await api('/api/email-templates', { method: 'POST', body: { name, subject: subject.value, body: body.value } }); formsKey = ''; await refresh(); toast('Saved as “' + name + '”. Find it on the Templates page.'); }
      catch (e) { note.textContent = e.message; note.hidden = false; }
    }));
    return h('div', { class: 'stack1' }, h('div', { class: 'row' }, pick, save), note);
  }

  // The "Insert a field" row: one button per question. Clicking drops {{question}} into the text.
  function fieldChips(titles, onPick) {
    return h('div', { class: 'fields' },
      h('div', { class: 'mut fhead' }, 'Insert a field', h('span', { class: 'help' }, ' Click one to drop in what the person typed for that question. It is filled in when the email is sent.')),
      h('div', { class: 'chips' }, titles.map((t) => h('button', { class: 'chip', type: 'button', title: t, onclick: () => onPick(t) }, h('span', { class: 'ct' }, t)))));
  }
  function h(tag, props, ...kids) {
    const e = document.createElement(tag);
    for (const [k, v] of Object.entries(props || {})) {
      if (k === 'class') e.className = v;
      else if (k.startsWith('on')) e.addEventListener(k.slice(2), v);
      else if (v === true) e.setAttribute(k, '');
      else if (v !== false && v != null) e.setAttribute(k, v);
    }
    for (const c of kids.flat()) if (c != null) e.append(c instanceof Node ? c : document.createTextNode(String(c)));
    return e;
  }

  let S = null, sends = [], filter = 'all', formsKey = '', view = null, TEMPLATES = [], EMAIL_TEMPLATES = [];
  let fixing = { id: null, value: '' }; // the Activity row whose address is being corrected
  const wz = { step: 0, formId: null, subject: null, body: null, recipient: null, key: '' };
  const THEME = 'ae-theme';
  function applyTheme(t) { if (t) document.documentElement.setAttribute('data-theme', t); else document.documentElement.removeAttribute('data-theme'); }
  applyTheme(localStorage.getItem(THEME));
  const effectiveTheme = () => document.documentElement.getAttribute('data-theme') || (matchMedia('(prefers-color-scheme:dark)').matches ? 'dark' : 'light');
  // No saved choice means "follow the system"; clicking saves an explicit light or dark.
  function makeThemeBtn() {
    const btn = h('button', { class: 'themebtn themefloat', type: 'button', id: 'theme' });
    const sync = () => {
      const dark = effectiveTheme() === 'dark';
      btn.setAttribute('aria-label', dark ? 'Switch to light mode' : 'Switch to dark mode'); btn.title = btn.getAttribute('aria-label');
      btn.replaceChildren(icon(dark ? 'sun' : 'moon'));
    };
    btn.addEventListener('click', () => { const t = effectiveTheme() === 'dark' ? 'light' : 'dark'; localStorage.setItem(THEME, t); applyTheme(t); sync(); });
    matchMedia('(prefers-color-scheme:dark)').addEventListener('change', sync);
    sync(); return btn;
  }
  const SVGNS = 'http://www.w3.org/2000/svg';
  // Icons come from the sprite in index.html; built with createElementNS so no markup strings are parsed.
  function icon(name) {
    const svg = document.createElementNS(SVGNS, 'svg'); svg.setAttribute('class', 'ic'); svg.setAttribute('aria-hidden', 'true');
    const use = document.createElementNS(SVGNS, 'use'); use.setAttribute('href', '#i-' + name); svg.append(use); return svg;
  }

  async function api(path, { method = 'GET', body } = {}) {
    const headers = { Authorization: 'Bearer ' + (sessionStorage.getItem(TK) || '') };
    if (body !== undefined) headers['Content-Type'] = 'application/json';
    const r = await fetch(path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) });
    let data = null;
    try { data = await r.json(); } catch (_) { /* no body */ }
    if (r.status === 401) { fatal('This tab’s session has ended. Open Auto Emailer again from the app.'); throw new Error('unauthorized'); }
    if (!r.ok) throw new Error((data && data.error) || 'Something went wrong.');
    return data;
  }

  let toastTimer;
  function toast(msg) {
    const t = $('#toast'); t.textContent = msg; t.classList.add('show');
    clearTimeout(toastTimer); toastTimer = setTimeout(() => t.classList.remove('show'), 3200);
  }
  function fatal(msg) { $('#app').replaceChildren(h('div', { class: 'wrap' }, h('div', { class: 'banner bad', role: 'alert' }, msg))); }
  async function busy(btn, label, fn) {
    const old = btn.textContent; btn.disabled = true; btn.textContent = label;
    try { await fn(); } catch (e) { if (e.message !== 'unauthorized') toast(e.message); } finally { btn.disabled = false; btn.textContent = old; }
  }
  const fmt = (sec) => sec ? new Date(sec * 1000).toLocaleString(undefined, { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' }) : '';

  // ---- layout ----
  function build() {
    $('#app').replaceChildren(makeThemeBtn(), h('div', { class: 'app', id: 'shell' },
      h('nav', { class: 'rail', 'aria-label': 'Main' },
        h('div', { class: 'brand' }, icon('mail'), 'Auto Emailer'),
        navBtn('activity', 'act', 'Activity'), navBtn('forms', 'form', 'Forms'), navBtn('rules', 'rule', 'Rules'), navBtn('templates', 'form', 'Templates'), navBtn('health', 'health', 'Health'), navBtn('plugins', 'plug', 'Plugins'), 
        h('div', { class: 'status', id: 'status' })),
      h('main', {},
        h('div', { id: 'banner' }),
        h('section', { id: 'setup', hidden: true, 'aria-labelledby': 'h-setup' }),
        h('section', { id: 'forms', hidden: true, 'aria-labelledby': 'h-forms' }),
        h('section', { id: 'rules', hidden: true, 'aria-labelledby': 'h-rules' }),
        h('section', { id: 'templates', hidden: true, 'aria-labelledby': 'h-tpl' }),
        h('section', { id: 'health', hidden: true, 'aria-labelledby': 'h-health' }),
        h('section', { id: 'plugins', hidden: true, 'aria-labelledby': 'h-plug' }),
        h('section', { id: 'activity', hidden: true, 'aria-labelledby': 'h-act' }))));
  }
  function navBtn(v, ic, label) {
    return h('button', { class: 'nav', id: 'nav-' + v, 'data-view': v, onclick: () => { view = v; showView(); if (v === 'health') loadHealth(); if (v === 'plugins') loadPlugins(); if (v === 'templates') loadTemplates(); } }, icon(ic), label, v === 'health' ? h('span', { class: 'badge', id: 'hbadge', hidden: true }) : null);
  }
  function showView() {
    if (view === null || (view !== 'setup' && !S.connected)) view = needsSetup() ? 'setup' : 'activity';
    const devOn = !!(S.developer || S.pluginCount > 0);
    $('#nav-plugins').hidden = !devOn;
    if (view === 'plugins' && !devOn) view = 'activity';
    $('#shell').classList.toggle('first', view === 'setup');
    $('#setup').hidden = view !== 'setup';
    document.querySelectorAll('.nav').forEach((n) => { if (n.dataset.view === view) n.setAttribute('aria-current', 'page'); else n.removeAttribute('aria-current'); });
    $('#forms').hidden = view !== 'forms';
    $('#rules').hidden = view !== 'rules';
    $('#templates').hidden = view !== 'templates';
    $('#health').hidden = view !== 'health';
    $('#plugins').hidden = view !== 'plugins';
    $('#activity').hidden = view !== 'activity';
  }

  function renderTop() {
    const st = $('#status'); st.replaceChildren(); st.classList.toggle('paused', !!S.paused);
    if (S.connected) {
      const sw = h('input', { type: 'checkbox', role: 'switch', checked: !S.paused, onchange: async (e) => {
        try { await api('/api/pause', { method: 'POST', body: { paused: !e.target.checked } }); toast(e.target.checked ? 'Auto-reply is on' : 'Auto-reply is paused'); refresh(); }
        catch (err) { toast(err.message); }
      } });
      st.append(h('label', { class: 'sw live' }, S.paused ? 'Auto-reply is paused' : 'Auto-reply is on', sw),
        h('div', { class: 'mut acct' }, 'Sending from ' + S.email),
        h('button', { class: 'btn sm', onclick: async (e) => busy(e.target, 'Disconnecting…', async () => {
          if (!confirm('Disconnect Google? Auto-reply stops until you sign in again.')) return;
          await api('/api/auth/disconnect', { method: 'POST' }); formsKey = ''; await refresh(); }) }, 'Disconnect'));
    }
    const b = $('#banner'); b.replaceChildren();
    if (!S.configured) b.append(h('div', { class: 'banner bad', role: 'alert' }, 'Google is not set up yet. Add your Google credentials to sign in.', h('button', { class: 'btn sm', onclick: startWizard }, 'Set up Google')));
    else if (S.connected && S.needsReauth) b.append(h('div', { class: 'banner bad', role: 'alert' }, 'Google sign-in expired. No emails go out until you reconnect.', h('button', { class: 'btn sm', onclick: signIn }, 'Reconnect Google')));
    else if (S.connected && S.paused) b.append(h('div', { class: 'banner', role: 'status' }, 'Auto-reply is paused. New responses are saved but not emailed until you turn it back on.'));
  }

  async function signIn() {
    try { const r = await api('/api/auth/start', { method: 'POST' }); window.open(r.url, '_blank', 'noopener'); toast('Finish signing in in the new tab.'); }
    catch (e) { toast(e.message); }
  }


  // ---- setup wizard ----
  const needsSetup = () => !S.connected || S.forms.length === 0;
  const STEPS = ['Connect Google', 'Pick your form', 'Write the email', 'Test and turn on'];
  const curForm = () => S.forms.find((f) => f.id === wz.formId) || null;

  function startWizard() { wz.formId = null; wz.subject = wz.body = wz.recipient = null; wz.step = S.connected ? 1 : 0; view = 'setup'; wz.key = ''; showView(); renderSetup(); }
  function go(n) { wz.step = n; wz.key = ''; renderSetup(); }

  function renderSetup() {
    if (view !== 'setup') return;
    if (!S.connected) wz.step = 0;
    const f = curForm();
    const key = [wz.step, S.connected, S.email, S.configured, wz.formId, f ? f.questions.length : 0].join('|');
    if (key === wz.key) return; // do not rebuild while someone is typing
    wz.key = key;
    const steps = h('ol', { class: 'steps', 'aria-label': 'Setup steps' }, STEPS.map((t, i) =>
      h('li', { class: i === wz.step ? 'on' : i < wz.step ? 'done' : '', 'aria-current': i === wz.step ? 'step' : null }, h('b', {}, i < wz.step ? icon('ok') : String(i + 1)), h('span', {}, t))));
    const panels = [stepConnect, stepForm, stepWrite, stepTest];
    $('#setup').replaceChildren(
      h('div', { class: 'head solo' }, h('div', {}, h('h1', { id: 'h-setup' }, 'Set up your first auto-reply'), h('p', { class: 'mut' }, 'Four short steps. Your responses and emails stay on this computer.'))),
      h('div', { class: 'wiz' }, steps, h('div', { class: 'panel' }, panels[wz.step]())));
  }

  function stepConnect() {
    const next = h('button', { class: 'btn pri', disabled: !S.connected, onclick: () => go(1) }, 'Continue');
    const skip = S.forms.length ? h('button', { class: 'btn', onclick: () => { view = 'activity'; showView(); } }, 'Skip, show me the app') : h('span', {});
    return h('div', { class: 'step' },
      h('h2', {}, 'Connect your Google account'),
      h('p', { class: 'mut' }, 'Emails are sent from your own Gmail address, so replies land in your inbox.'),
      h('ul', { class: 'perm' }, h('li', {}, 'Send emails for you'), h('li', {}, 'Read the questions and answers of forms you pick'), h('li', {}, 'Never read your inbox or other files')),
      !S.configured ? credsPanel(true) : null,
      S.connected
        ? h('div', { class: 'who' }, icon('ok'), 'Connected as ' + S.email)
        : h('button', { class: 'gbtn', disabled: !S.configured, onclick: signIn }, 'Sign in with Google'),
      S.configured && !S.connected && !S.credsLocked ? credsPanel(false) : null,
      h('div', { class: 'foot' }, skip, next));
  }


  // ---- Google credentials, pasted into the app ----
  const ext = (href, text) => h('a', { href, target: '_blank', rel: 'noopener noreferrer' }, text);
  function credsPanel(open) {
    const id = h('input', { type: 'text', autocomplete: 'off', spellcheck: 'false', placeholder: '123456789-abc….apps.googleusercontent.com', 'aria-label': 'Client ID', value: '' });
    const secret = h('input', { type: 'password', autocomplete: 'off', spellcheck: 'false', placeholder: 'GOCSPX-…', 'aria-label': 'Client secret', value: '' });
    const err = h('p', { class: 'err', role: 'alert', hidden: true });
    const save = h('button', { class: 'btn pri', type: 'button' }, 'Save and continue');
    save.addEventListener('click', () => busy(save, 'Saving…', async () => {
      err.hidden = true;
      try { await api('/api/google/credentials', { method: 'PUT', body: { clientId: id.value, clientSecret: secret.value } }); wz.key = ''; await refresh(); toast('Saved. Now sign in with Google.'); }
      catch (e) { err.textContent = e.message; err.hidden = false; }
    }));
    const steps = h('ol', { class: 'credsteps' },
      h('li', {}, ext('https://console.cloud.google.com/projectcreate', 'Create a Google Cloud project'), ' (free). Any name is fine.'),
      h('li', {}, 'Turn on these two services: ', ext('https://console.cloud.google.com/apis/library/gmail.googleapis.com', 'Gmail API'), ' and ', ext('https://console.cloud.google.com/apis/library/forms.googleapis.com', 'Google Forms API'),
        '. For the Google Slides PDF option also turn on ', ext('https://console.cloud.google.com/apis/library/drive.googleapis.com', 'Drive API'), ' and ', ext('https://console.cloud.google.com/apis/library/slides.googleapis.com', 'Slides API'), '.'),
      h('li', {}, 'Open the ', ext('https://console.cloud.google.com/auth/overview', 'consent screen settings'), '. Choose ', h('b', {}, 'External'), ', add your Gmail address as a ', h('b', {}, 'Test user'), ', and under Data access add the scopes ', h('code', {}, 'gmail.send'), ', ', h('code', {}, 'forms.body.readonly'), ' and ', h('code', {}, 'forms.responses.readonly'), '.'),
      h('li', {}, 'Open ', ext('https://console.cloud.google.com/apis/credentials', 'Credentials'), ', press ', h('b', {}, 'Create credentials, OAuth client ID'), ', choose ', h('b', {}, 'Desktop app'), ', and copy the Client ID and Client secret here:'));
    const body = h('div', { class: 'stack1' }, steps,
      h('label', { class: 'f' }, 'Client ID', id), h('label', { class: 'f' }, 'Client secret', secret),
      err, h('div', {}, save),
      h('p', { class: 'mut' }, 'They are kept only on this computer (the secret in your system’s password vault). While Google shows “unverified app”, press Advanced, then continue. Only the Gmail addresses you list as Test users can sign in.'));
    if (S.configured) {
      const clear = h('button', { class: 'btn sm', type: 'button' }, 'Remove saved credentials');
      clear.addEventListener('click', () => busy(clear, 'Removing…', async () => {
        if (!confirm('Remove the saved Google credentials? You will need to enter them again to sign in.')) return;
        try { await api('/api/google/credentials', { method: 'DELETE' }); wz.key = ''; await refresh(); } catch (e) { err.textContent = e.message; err.hidden = false; }
      }));
      body.append(h('div', {}, clear));
    }
    const box = h('details', { class: 'creds' }, h('summary', {}, S.configured ? 'Use different Google credentials (Client ID: ' + S.clientId.slice(0, 12) + '…)' : 'Set up Google access (one time, about 10 minutes)'), body);
    box.open = !!open;
    return box;
  }

  function stepForm() {
    const f = curForm();
    const input = h('input', { type: 'text', id: 'link', 'aria-describedby': 'link-help', autocomplete: 'off', value: '' });
    const err = h('p', { class: 'err', role: 'alert', hidden: true });
    const add = h('button', { class: 'btn' }, 'Find my form');
    add.addEventListener('click', () => busy(add, 'Looking…', async () => {
      err.hidden = true; input.removeAttribute('aria-invalid');
      try {
        const r = await api('/api/forms', { method: 'POST', body: { link: input.value } });
        wz.formId = r.id; wz.recipient = r.recipientQuestionId || ''; wz.subject = r.subject; wz.body = r.body;
        S = await api('/api/status'); wz.key = ''; renderSetup();
      } catch (e) { err.textContent = e.message; err.hidden = false; input.setAttribute('aria-invalid', 'true'); }
    }));
    const recip = f ? h('select', { id: 'recip' },
      h('option', { value: '', disabled: true, selected: !wz.recipient }, 'Choose a question…'),
      f.questions.map((q) => h('option', { value: q.id, title: q.title, selected: q.id === wz.recipient }, shorten(q.title))),
      h('option', { value: '__respondent__', selected: wz.recipient === '__respondent__' }, 'The email the form collected automatically')) : null;
    if (recip) recip.addEventListener('change', () => { wz.recipient = recip.value; next.disabled = !recip.value; });
    const next = h('button', { class: 'btn pri', disabled: !f || !wz.recipient, onclick: () => go(2) }, 'Continue');
    return h('div', { class: 'step' },
      h('h2', {}, 'Which form should get an auto-reply?'),
      f ? h('div', { class: 'who' }, icon('ok'), 'Found “' + f.title + '”') : null,
      h('label', { class: 'f' }, f ? 'Use a different form' : 'Link to your Google Form',
        h('span', { class: 'help', id: 'link-help' }, 'Open the form for editing and copy the address from the browser. It contains /edit.'), input),
      err, h('div', {}, add),
      recip ? h('label', { class: 'f' }, 'Which question holds the person’s email?', h('span', { class: 'help' }, 'The reply goes only to this address. The form needs a question that asks for an email address, or “Collect email addresses” turned on in its settings.'), recip) : null,
      h('div', { class: 'foot' }, h('button', { class: 'btn', onclick: () => go(0) }, 'Back'), next));
  }

  function stepWrite() {
    const f = curForm(); if (!f) { wz.step = 1; return stepForm(); }
    if (wz.subject === null) { wz.subject = f.subject; wz.body = f.body; }
    const subject = h('input', { type: 'text', id: 'wsub', value: wz.subject, maxlength: '200' });
    const body = h('textarea', { id: 'wbody' }, wz.body);
    const pSub = h('div', {}), pBody = h('p', {});
    const known = new Map(f.questions.map((q) => [q.title.toLowerCase(), q.title]));
    const prev = (t) => { const out = []; let last = 0; for (const m of t.matchAll(TOKEN_RE)) {
      out.push(t.slice(last, m.index)); const hit = known.get(m[1].trim().toLowerCase());
      out.push(hit ? '[' + hit + ']' : h('mark', {}, m[0])); last = m.index + m[0].length; } out.push(t.slice(last)); return out; };
    const refreshPreview = () => { wz.subject = subject.value; wz.body = body.value; pSub.replaceChildren('Subject: ', h('b', {}, prev(subject.value))); pBody.replaceChildren(...prev(body.value)); };
    subject.addEventListener('input', refreshPreview); body.addEventListener('input', refreshPreview); refreshPreview();
    const chips = fieldChips(f.questions.map((q) => q.title), (t) => { insertAnswer(body, t); refreshPreview(); });
    const err = h('p', { class: 'err', role: 'alert', hidden: true });
    const next = h('button', { class: 'btn pri' }, 'Continue');
    next.addEventListener('click', () => busy(next, 'Saving…', async () => {
      err.hidden = true; body.removeAttribute('aria-invalid');
      try { await saveForm(f, true); go(3); }
      catch (e) { err.textContent = e.message; err.hidden = false; body.setAttribute('aria-invalid', 'true'); }
    }));
    return h('div', { class: 'step' },
      h('h2', {}, 'Write the email'),
      h('div', { class: 'two' },
        h('div', { class: 'stack1' },
          emailTemplatePicker(f, subject, body),
          h('label', { class: 'f' }, 'Subject', h('span', { class: 'help' }, 'Use the buttons below to drop in a person’s answer.'), subject),
          h('label', { class: 'f' }, 'Message', body),
          chips),
        h('div', {}, h('div', { class: 'mut pvl' }, 'Preview'), h('div', { class: 'mail', 'aria-live': 'polite' }, pSub, pBody))),
      err,
      h('div', { class: 'foot' }, h('button', { class: 'btn', onclick: () => go(1) }, 'Back'), next));
  }

  async function saveForm(f, paused) {
    await api('/api/forms/' + f.id, { method: 'PUT', body: { recipientQuestionId: wz.recipient, paused, subject: wz.subject, body: wz.body } });
    S = await api('/api/status');
  }

  function stepTest() {
    const f = curForm(); if (!f) { wz.step = 1; return stepForm(); }
    const test = h('button', { class: 'btn', onclick: (e) => busy(e.currentTarget, 'Sending test…', async () => {
      const r = await api('/api/forms/' + f.id + '/test', { method: 'POST' }); toast('Test sent to ' + r.sentTo + '. Check your inbox.'); }) }, icon('mail'), 'Send test to me');
    const go_ = h('button', { class: 'btn pri' }, 'Turn on auto-reply');
    go_.addEventListener('click', () => busy(go_, 'Turning on…', async () => {
      await saveForm(f, false); formsKey = ''; view = 'activity'; wz.formId = null; await refresh(); toast('Auto-reply is on for ' + f.title); }));
    return h('div', { class: 'step' },
      h('h2', {}, 'Send yourself a test, then turn it on'),
      h('p', { class: 'mut' }, 'The test goes to ' + S.email + ' only. Nobody else is emailed until you turn this on.'),
      h('div', {}, test),
      h('p', { class: 'mut' }, 'After that, the app checks for new responses every few minutes. Only people who fill in the form from now on get an email.'),
      h('div', { class: 'foot' }, h('button', { class: 'btn', onclick: () => go(2) }, 'Back'), go_));
  }

  // ---- forms ----
  const TOKEN_RE = /\{\{\s*([^{}]+?)\s*\}\}/g;

  function renderForms() {
    const box = $('#forms'); if (!S.connected) return;
    const key = JSON.stringify([S.developer, S.pluginCount, S.pdfBrowser, S.office, S.officeFetch, S.officeOwn, S.driveFile, S.driveFull, S.credsLocked, TEMPLATES.map((t) => [t.id, t.name]), EMAIL_TEMPLATES.map((t) => [t.id, t.name]), S.forms.map((f) => [f.id, f.recipientQuestionId, f.paused, f.subject, f.body, f.pdf])]);
    if (key === formsKey) return; // do not rebuild while someone is typing
    formsKey = key;
    box.replaceChildren(
      h('div', { class: 'head' }, h('div', {}, h('h1', { id: 'h-forms' }, 'Forms'), h('p', { class: 'mut' }, 'Each form gets its own reply. Only new responses are emailed.')), h('button', { class: 'btn', onclick: startWizard }, 'Guided setup')),
      h('div', { class: 'stack' }));
    const list = box.lastChild;
    list.append(addFormPanel());
    S.forms.forEach((f) => list.append(formPanel(f)));
    list.append(advancedPanel());
  }


  function advancedPanel() {
    const locked = S.pluginCount > 0;
    const sw = h('input', { type: 'checkbox', role: 'switch', checked: !!(S.developer || locked), disabled: locked });
    sw.addEventListener('change', async () => {
      try { await api('/api/developer', { method: 'PUT', body: { enabled: sw.checked } }); formsKey = ''; await refresh(); toast(sw.checked ? 'Developer features are on. Plugins is in the menu' : 'Developer features are off'); }
      catch (e) { sw.checked = !sw.checked; toast(e.message); }
    });
    return h('section', { class: 'panel' },
      h('h2', {}, 'Advanced'),
      h('label', { class: 'sw' }, 'Show developer features', sw),
      h('p', { class: 'mut' }, locked ? 'Plugins stay visible while any are installed. Delete them to hide this again.'
        : 'Adds Plugins to the menu: small scripts for people who write code. You do not need this to use Auto Emailer.'));
  }

  function addFormPanel() {
    const input = h('input', { type: 'text', id: 'link', 'aria-describedby': 'link-help', autocomplete: 'off' });
    const err = h('p', { class: 'err', role: 'alert', hidden: true });
    const btn = h('button', { class: 'btn pri' }, 'Add form');
    btn.addEventListener('click', () => busy(btn, 'Adding…', async () => {
      err.hidden = true; input.removeAttribute('aria-invalid');
      try { await api('/api/forms', { method: 'POST', body: { link: input.value } }); input.value = ''; formsKey = ''; await refresh(); toast('Form added. It stays off until you switch Auto-reply on for it.'); }
      catch (e) { err.textContent = e.message; err.hidden = false; input.setAttribute('aria-invalid', 'true'); }
    }));
    return h('section', { class: 'panel' },
      h('h2', {}, S.forms.length ? 'Add another form' : 'Add your first form'),
      h('label', { class: 'f' }, 'Link to your Google Form', h('span', { class: 'help', id: 'link-help' }, 'Open the form for editing and copy the address from the browser. It contains /edit.'), input),
      err, h('div', { class: 'row' }, btn));
  }

  // ---- PDF attachment (in-app template, printed by Chrome or Edge on this computer) ----
  const PDF_COLORS = [['#4338CA', 'Purple'], ['#17703F', 'Green'], ['#B3261E', 'Red'], ['#8F5200', 'Amber'], ['#0E7490', 'Teal'], ['#16181F', 'Black']];
  const MAX_LOGO = 300 * 1024;

  // The design form used both for a form's own PDF and for saved templates.
  // opts: { d: the design, fields: question titles for the buttons and preview, logoURL: where to fetch the saved logo, err }
  function designFields(opts) {
    const d = opts.d || { filename: 'Your document', title: '', body: '', footer: '', color: PDF_COLORS[0][0], hasLogo: false };
    const err = opts.err;
    const st = { color: d.color, logo: null /* new data URL */, removeLogo: false, existing: null };
    const known = new Map(opts.fields.map((t) => [t.toLowerCase(), t]));
    const show = (t) => { const out = []; let last = 0; for (const m of t.matchAll(TOKEN_RE)) { out.push(t.slice(last, m.index)); const hit = known.get(m[1].trim().toLowerCase()); out.push(hit ? '[' + hit + ']' : m[0]); last = m.index + m[0].length; } out.push(t.slice(last)); return out.join(''); };

    const filename = h('input', { type: 'text', maxlength: '100', value: d.filename, 'aria-label': 'PDF file name' });
    const title = h('input', { type: 'text', maxlength: '120', value: d.title, 'aria-label': 'PDF title' });
    const body = h('textarea', { 'aria-label': 'PDF text' }, d.body);
    const footer = h('input', { type: 'text', maxlength: '300', value: d.footer, 'aria-label': 'PDF footer' });

    // live preview, built from text nodes only
    const pBar = h('div', { class: 'pbar' }), pLogo = h('img', { class: 'plogo', alt: '', hidden: true }), pTitle = h('div', { class: 'ptitle' }), pBody = h('div', { class: 'pbody' }), pFoot = h('div', { class: 'pfoot' });
    const paper = h('div', { class: 'paper', 'aria-label': 'Preview of the PDF' }, pBar, pLogo, pTitle, pBody, pFoot);
    const refreshPreview = () => {
      paper.style.setProperty('--pc', st.color);
      pTitle.textContent = show(title.value); pBody.textContent = show(body.value); pFoot.textContent = show(footer.value); pFoot.hidden = !footer.value.trim();
      const src = st.logo || (!st.removeLogo && st.existing) || null; pLogo.hidden = !src; if (src) pLogo.setAttribute('src', src);
    };
    [title, body, footer].forEach((e) => e.addEventListener('input', refreshPreview));
    if (d.hasLogo && opts.logoURL) api(opts.logoURL).then((r) => { st.existing = r.data; refreshPreview(); }).catch(() => {});

    const swatches = PDF_COLORS.map(([c, name]) => {
      const b = h('button', { type: 'button', class: 'swatch', 'aria-label': name, 'aria-pressed': String(c === st.color), title: name });
      b.style.setProperty('--sw', c);
      b.addEventListener('click', () => { st.color = c; swatches.forEach((x) => x.setAttribute('aria-pressed', String(x === b))); refreshPreview(); });
      return b;
    });
    const logoIn = h('input', { type: 'file', accept: 'image/png,image/jpeg', 'aria-label': 'Logo picture' });
    logoIn.addEventListener('change', () => {
      err.hidden = true; const file = logoIn.files[0]; if (!file) return;
      if (!['image/png', 'image/jpeg'].includes(file.type)) { err.textContent = 'The logo must be a PNG or JPEG picture.'; err.hidden = false; logoIn.value = ''; return; }
      if (file.size > MAX_LOGO) { err.textContent = 'The logo is too big. Use a picture under 300 KB.'; err.hidden = false; logoIn.value = ''; return; }
      const rd = new FileReader(); rd.onload = () => { st.logo = String(rd.result); st.removeLogo = false; refreshPreview(); }; rd.readAsDataURL(file);
    });
    const noLogo = h('button', { class: 'btn sm', type: 'button', onclick: () => { st.logo = null; st.removeLogo = true; logoIn.value = ''; refreshPreview(); } }, 'Remove logo');
    const chips = fieldChips(opts.fields, (t) => { insertAnswer(body, t); refreshPreview(); });
    refreshPreview();
    const node = h('div', { class: 'two' },
      h('div', { class: 'stack1' },
        h('label', { class: 'f' }, 'File name', h('span', { class: 'help' }, 'Fields work here too, for example Certificate - {{Name}}. “.pdf” is added for you.'), filename),
        h('label', { class: 'f' }, 'Title', title),
        h('label', { class: 'f' }, 'Text', body),
        chips,
        h('label', { class: 'f' }, 'Footer (optional)', footer),
        h('div', { class: 'f' }, 'Colour', h('div', { class: 'swatches', role: 'group', 'aria-label': 'Colour' }, swatches)),
        h('label', { class: 'f' }, 'Logo (optional, PNG or JPEG, under 300 KB)', logoIn), h('div', {}, noLogo)),
      h('div', {}, h('div', { class: 'mut pvl' }, 'Preview'), paper));
    return { node, values: () => ({ filename: filename.value, title: title.value, body: body.value, footer: footer.value, color: st.color, logo: st.logo || '', removeLogo: st.removeLogo }) };
  }

  function designEditor(f) {
    const d = (f.pdf && f.pdf.design) || null;
    const on = h('input', { type: 'checkbox', role: 'switch', checked: f.pdf.mode === 'design' });
    const err = h('p', { class: 'err', role: 'alert', hidden: true });
    const ed = designFields({ d, fields: f.questions.map((q) => q.title), logoURL: '/api/forms/' + f.id + '/pdf/design/logo', err });
    const save = h('button', { class: 'btn', type: 'button' }, 'Save PDF settings');
    save.addEventListener('click', () => busy(save, 'Saving…', async () => {
      err.hidden = true;
      try {
        await api('/api/forms/' + f.id + '/pdf/design', { method: 'PUT', body: ed.values() });
        await setPdfMode(f, 'design', on.checked);
        formsKey = ''; await refresh(); toast(on.checked ? 'PDF attachment is on' : 'PDF attachment is off');
      } catch (e) { err.textContent = e.message; err.hidden = false; }
    }));
    return h('div', { class: 'stack1' },
      !S.pdfBrowser ? h('div', { class: 'banner', role: 'status' }, 'Making PDFs needs Google Chrome or Microsoft Edge on this computer, and none was found. Install one and reload this page.') : null,
      h('label', { class: 'sw' }, 'Attach a PDF to each reply', on),
      ed.node, err, h('div', {}, save));
  }

  // ---- PDF attachment from a saved template (made on the Templates page) ----
  function templateEditor(f) {
    const on = h('input', { type: 'checkbox', role: 'switch', checked: f.pdf.mode === 'template' });
    const err = h('p', { class: 'err', role: 'alert', hidden: true });
    const pick = h('select', { id: 'tplpick-' + f.id, 'aria-label': 'Saved template' },
      h('option', { value: '', disabled: true, selected: !f.pdf.templateId }, TEMPLATES.length ? 'Choose a template…' : 'No templates yet'),
      TEMPLATES.map((t) => h('option', { value: String(t.id), selected: t.id === f.pdf.templateId }, t.name)));
    const save = h('button', { class: 'btn', type: 'button' }, 'Use this template');
    save.addEventListener('click', () => busy(save, 'Saving…', async () => {
      err.hidden = true;
      try {
        if (!pick.value) throw new Error('Choose a template first.');
        await api('/api/forms/' + f.id + '/pdf/template', { method: 'PUT', body: { templateId: Number(pick.value) } });
        await setPdfMode(f, 'template', on.checked);
        formsKey = ''; await refresh(); toast(on.checked ? 'PDF attachment is on' : 'Template chosen');
      } catch (e) { err.textContent = e.message; err.hidden = false; }
    }));
    const go = h('button', { class: 'btn', type: 'button', onclick: () => { tv.tab = 'pdf'; tv.editing = null; view = 'templates'; showView(); loadTemplates(); } }, 'Open the Templates page');
    return h('div', { class: 'stack1' },
      !S.pdfBrowser ? h('div', { class: 'banner', role: 'status' }, 'Making PDFs needs Google Chrome or Microsoft Edge on this computer, and none was found. Install one and reload this page.') : null,
      h('p', { class: 'mut' }, 'Templates are designs you make once on the Templates page and reuse on any form. Every field in the template must be a question on this form.'),
      h('label', { class: 'f' }, 'Template', pick),
      h('label', { class: 'sw' }, 'Attach a PDF to each reply', on),
      err, h('div', { class: 'row' }, save, go));
  }

  // ---- PDF attachment: one place, three ways to make it ----
  // Turns this option on (and any other off), or turns the PDF off if this option was the active one.
  async function setPdfMode(f, opt, on) {
    const cur = f.pdf.mode;
    const want = on ? opt : (cur === opt ? 'off' : cur);
    if (want !== cur) await api('/api/forms/' + f.id + '/pdf/mode', { method: 'PUT', body: { mode: want } });
  }

  const pdfTab = new Map(); // which option's editor each form is showing

  function pdfSection(f) {
    const p = f.pdf || { mode: 'off' };
    const OPTIONS = [
      ['design', 'Design it here', 'Pick a title, text, colour and logo.', S.pdfBrowser ? '' : 'Needs Chrome or Edge', designEditor],
      ['template', 'From a saved template', 'Reuse a design from the Templates page.', S.pdfBrowser ? '' : 'Needs Chrome or Edge', templateEditor],
      ['pptx', 'From a PowerPoint file', 'Use a page you made in PowerPoint.', S.office ? '' : 'Needs LibreOffice', pptxEditor],
      ['slides', 'From Google Slides', 'Design it in Google Slides, in your own Drive.', S.driveFile ? '' : 'Needs Google Drive access', slidesEditor],
    ];
    let cur = pdfTab.get(f.id) || (OPTIONS.some((o) => o[0] === p.mode) ? p.mode : 'design');
    const holder = h('div', { class: 'optbody' });
    const cards = OPTIONS.map(([key, title, hint, need]) => {
      const c = h('button', { class: 'opt', type: 'button', role: 'radio', 'aria-checked': String(key === cur) },
        h('b', {}, title), h('span', { class: 'mut' }, hint),
        h('span', { class: 'tag' + (p.mode === key ? ' on' : need ? ' warn' : '') }, p.mode === key ? 'On' : need || 'Ready'));
      c.addEventListener('click', () => { cur = key; pdfTab.set(f.id, key); show(); });
      return c;
    });
    function show() {
      stopOfficePoll();
      cards.forEach((c, i) => c.setAttribute('aria-checked', String(OPTIONS[i][0] === cur)));
      holder.replaceChildren(OPTIONS.find((o) => o[0] === cur)[4](f));
    }
    show();
    return h('div', { class: 'pdfbox' },
      h('h3', {}, 'PDF attachment'),
      h('p', { class: 'mut' }, 'Optional. Each reply carries a PDF with the person’s answers filled in. It is made on this computer, so answers never leave it. Choose how to make it:'),
      h('div', { class: 'opts', role: 'radiogroup', 'aria-label': 'How to make the PDF' }, cards),
      holder,
      h('p', { class: 'mut' }, 'Use “Send test to me” to receive a real PDF.'));
  }


  // ---- Templates page: PDF designs made once, used by any form ----
  const tv = { tab: 'email', editing: null /* null = list, 0 = new, id = editing */ };

  async function loadTemplates() {
    try { TEMPLATES = await api('/api/pdf-templates'); EMAIL_TEMPLATES = await api('/api/email-templates'); } catch (_) { return; }
    drawTemplates();
  }

  function drawTemplates() {
    const box = $('#templates'); if (!S || !S.connected) return;
    const done = async (msg) => { tv.editing = null; formsKey = ''; await loadTemplates(); await refresh(); if (msg) toast(msg); };
    if (tv.editing !== null) { box.replaceChildren(tv.tab === 'email' ? emailTemplateForm(tv.editing, done) : templateForm(tv.editing, done)); return; }
    if (tv.tab === 'email') { drawEmailTemplates(box, done); return; }
    const rows = TEMPLATES.map((t) => {
      const del = h('button', { class: 'btn sm danger', type: 'button', disabled: t.uses > 0, title: t.uses ? 'Forms still use it' : '' }, 'Delete');
      del.addEventListener('click', () => busy(del, 'Deleting…', async () => {
        if (!confirm('Delete the template “' + t.name + '”?')) return;
        try { await api('/api/pdf-templates/' + t.id, { method: 'DELETE' }); await done('Template deleted'); } catch (e) { toast(e.message); }
      }));
      return h('div', { class: 'panel trow' },
        h('div', {}, h('b', {}, t.name), h('div', { class: 'mut' }, t.title ? '“' + shorten(t.title, 60) + '”' : 'No title', ' · ', t.uses ? 'used by ' + t.uses + (t.uses === 1 ? ' form' : ' forms') : 'not used yet')),
        h('div', { class: 'row' }, h('button', { class: 'btn sm', type: 'button', onclick: () => { tv.editing = t.id; drawTemplates(); } }, 'Edit'), del));
    });
    box.replaceChildren(
      h('div', { class: 'head' }, h('div', {}, h('h1', { id: 'h-tpl' }, 'Templates'), h('p', { class: 'mut' }, 'Design a PDF once, then pick it on any form under PDF attachment.')),
        h('button', { class: 'btn pri', onclick: () => { tv.editing = 0; drawTemplates(); } }, 'New PDF template')),
      tplTabs(),
      h('div', { class: 'stack' }, rows.length ? rows : h('section', { class: 'panel' }, h('p', { class: 'mut' }, 'No templates yet. Press New template to make your first one.'))));
  }


  function tplTabs() {
    const tab = (key, label) => h('button', { class: 'btn' + (tv.tab === key ? ' pri' : ''), type: 'button', 'aria-pressed': String(tv.tab === key), onclick: () => { tv.tab = key; tv.editing = null; drawTemplates(); } }, label);
    return h('div', { class: 'row tabs', role: 'group', 'aria-label': 'Kind of template' }, tab('email', 'Emails'), tab('pdf', 'PDFs'));
  }

  function drawEmailTemplates(box, done) {
    const rows = EMAIL_TEMPLATES.map((t) => {
      const del = h('button', { class: 'btn sm danger', type: 'button' }, 'Delete');
      del.addEventListener('click', () => busy(del, 'Deleting…', async () => {
        if (!confirm('Delete the saved email “' + t.name + '”? Forms that already used it keep their text.')) return;
        try { await api('/api/email-templates/' + t.id, { method: 'DELETE' }); await done('Template deleted'); } catch (e) { toast(e.message); }
      }));
      return h('div', { class: 'panel trow' },
        h('div', {}, h('b', {}, t.name), h('div', { class: 'mut' }, 'Subject: ', shorten(t.subject, 70))),
        h('div', { class: 'row' }, h('button', { class: 'btn sm', type: 'button', onclick: () => { tv.editing = t.id; drawTemplates(); } }, 'Edit'), del));
    });
    box.replaceChildren(
      h('div', { class: 'head' }, h('div', {}, h('h1', { id: 'h-tpl' }, 'Templates'), h('p', { class: 'mut' }, 'Write an email once, then start from it on any form. It is copied, so changing a template later does not change forms that already used it.')),
        h('button', { class: 'btn pri', onclick: () => { tv.editing = 0; drawTemplates(); } }, 'New email template')),
      tplTabs(),
      h('div', { class: 'stack' }, rows.length ? rows : h('section', { class: 'panel' }, h('p', { class: 'mut' }, 'No saved emails yet. Press New email template, or use Save as template while writing a form’s email.'))));
  }

  function emailTemplateForm(id, done) {
    const t = id ? EMAIL_TEMPLATES.find((x) => x.id === id) : null;
    const err = h('p', { class: 'err', role: 'alert', hidden: true });
    const name = h('input', { type: 'text', maxlength: '60', value: t ? t.name : '', 'aria-label': 'Template name', placeholder: 'For example Thank you' });
    const subject = h('input', { type: 'text', maxlength: '200', value: t ? t.subject : '', 'aria-label': 'Subject' });
    const body = h('textarea', { 'aria-label': 'Message' }, t ? t.body : '');
    const fields = [...new Set(S.forms.flatMap((f) => f.questions.map((q) => q.title)))];
    const chips = fieldChips(fields, (q) => insertAnswer(body, q));
    const save = h('button', { class: 'btn pri', type: 'button' }, id ? 'Save changes' : 'Save template');
    save.addEventListener('click', () => busy(save, 'Saving…', async () => {
      err.hidden = true;
      try {
        await api(id ? '/api/email-templates/' + id : '/api/email-templates', { method: id ? 'PUT' : 'POST', body: { name: name.value, subject: subject.value, body: body.value } });
        await done(id ? 'Template saved' : 'Template created');
      } catch (e) { err.textContent = e.message; err.hidden = false; }
    }));
    return h('div', { class: 'stack' },
      h('div', { class: 'head' }, h('div', {}, h('h1', { id: 'h-tpl' }, id ? 'Edit email template' : 'New email template'), h('p', { class: 'mut' }, 'When you use it on a form, every {{field}} must match a question on that form.')),
        h('button', { class: 'btn', type: 'button', onclick: () => { tv.editing = null; drawTemplates(); } }, 'Back')),
      h('section', { class: 'panel stack1' },
        h('label', { class: 'f' }, 'Template name', name), h('label', { class: 'f' }, 'Subject', subject), h('label', { class: 'f' }, 'Message', body),
        fields.length ? chips : h('p', { class: 'mut' }, 'Add a form first to get buttons for its questions. You can also type {{Name}} yourself.'),
        err, h('div', {}, save)));
  }

  function templateForm(id, done) {
    const t = id ? TEMPLATES.find((x) => x.id === id) : null;
    const err = h('p', { class: 'err', role: 'alert', hidden: true });
    const name = h('input', { type: 'text', maxlength: '60', value: t ? t.name : '', 'aria-label': 'Template name', placeholder: 'For example Certificate' });
    // The buttons offer every question title from your forms; you can also type {{any field}} yourself.
    const fields = [...new Set(S.forms.flatMap((f) => f.questions.map((q) => q.title)))];
    const ed = designFields({ d: t || null, fields, logoURL: t ? '/api/pdf-templates/' + t.id + '/logo' : '', err });
    const save = h('button', { class: 'btn pri', type: 'button' }, id ? 'Save changes' : 'Save template');
    save.addEventListener('click', () => busy(save, 'Saving…', async () => {
      err.hidden = true;
      try {
        await api(id ? '/api/pdf-templates/' + id : '/api/pdf-templates', { method: id ? 'PUT' : 'POST', body: { name: name.value, ...ed.values() } });
        await done(id ? 'Template saved' : 'Template created');
      } catch (e) { err.textContent = e.message; err.hidden = false; }
    }));
    return h('div', { class: 'stack' },
      h('div', { class: 'head' }, h('div', {}, h('h1', { id: 'h-tpl' }, id ? 'Edit template' : 'New template'), h('p', { class: 'mut' }, 'Every {{field}} must match a question on each form that uses this template.')),
        h('button', { class: 'btn', type: 'button', onclick: () => { tv.editing = null; drawTemplates(); } }, 'Back')),
      h('section', { class: 'panel stack1' }, h('label', { class: 'f' }, 'Template name', name), ed.node, err, h('div', {}, save)));
  }

  // ---- PDF attachment from a PowerPoint file (filled in, then converted by LibreOffice on this computer) ----
  const MAX_PPTX = 15 * 1024 * 1024;
  const PPTX_MIME = 'application/vnd.openxmlformats-officedocument.presentationml.presentation';

  async function uploadPPTX(formId, file) {
    const r = await fetch('/api/forms/' + formId + '/pdf/pptx/file?name=' + encodeURIComponent(file.name), {
      method: 'PUT', headers: { Authorization: 'Bearer ' + (sessionStorage.getItem(TK) || ''), 'Content-Type': PPTX_MIME }, body: file });
    let data = null; try { data = await r.json(); } catch (_) { /* no body */ }
    if (r.status === 401) { fatal('This tab’s session has ended. Open Auto Emailer again from the app.'); throw new Error('unauthorized'); }
    if (!r.ok) throw new Error((data && data.error) || 'That file could not be uploaded.');
    return data;
  }

  function installHelp() {
    const p = (navigator.platform || '') + ' ' + (navigator.userAgent || '');
    if (/Win/i.test(p)) return ['On Windows you can also type this in a Command Prompt:', 'winget install TheDocumentFoundation.LibreOffice'];
    if (/Mac/i.test(p)) return ['On a Mac with Homebrew you can also type this in Terminal:', 'brew install --cask libreoffice'];
    return ['On Linux, use your software centre or package manager and install “libreoffice-impress”.', ''];
  }

  let officeTimer = null;
  const stopOfficePoll = () => { if (officeTimer) { clearInterval(officeTimer); officeTimer = null; } };
  const RUNNING = ['downloading', 'verifying', 'unpacking'];
  const mb = (n) => Math.round(n / 1048576) + ' MB';

  // Asks first, then downloads LibreOffice from libreoffice.org into the app's own folder, with progress and Cancel.
  function officeFetchBox() {
    const status = h('p', { class: 'mut', role: 'status' });
    const fill = h('i', {});
    const meter = h('div', { class: 'bar', role: 'progressbar', 'aria-valuemin': '0', 'aria-valuemax': '100', 'aria-label': 'LibreOffice download', hidden: true }, fill);
    const go = h('button', { class: 'btn pri sm', type: 'button' }, 'Download LibreOffice (about 350 MB)');
    const stop = h('button', { class: 'btn sm', type: 'button', hidden: true }, 'Cancel');
    const paint = (st) => {
      const run = RUNNING.includes(st.phase);
      go.hidden = run; stop.hidden = !run; meter.hidden = !run;
      const pct = st.total ? Math.min(100, Math.round(st.done * 100 / st.total)) : 0;
      fill.style.width = pct + '%'; meter.setAttribute('aria-valuenow', String(pct));
      status.textContent = st.phase === 'downloading' ? 'Downloading… ' + mb(st.done) + (st.total ? ' of ' + mb(st.total) : '')
        : st.phase === 'verifying' ? 'Checking the download…' : st.phase === 'unpacking' ? 'Unpacking. This can take a few minutes…' : st.phase === 'error' ? st.error : '';
      status.className = st.phase === 'error' ? 'err' : 'mut';
    };
    const poll = async () => {
      if (!status.isConnected) { stopOfficePoll(); return; }
      try {
        const r = await api('/api/office'); paint(r.state);
        if (r.state.phase === 'done') { stopOfficePoll(); formsKey = ''; await refresh(); toast('LibreOffice is ready'); }
        else if (!RUNNING.includes(r.state.phase)) stopOfficePoll();
      } catch (_) { /* try again on the next tick */ }
    };
    const startPoll = () => { stopOfficePoll(); officeTimer = setInterval(poll, 1000); };
    go.addEventListener('click', async () => {
      if (!confirm('Download LibreOffice (about 350 MB) from libreoffice.org?\n\nIt is saved inside Auto Emailer’s own folder. Nothing else on this computer is changed, and you can remove it later.')) return;
      try { await api('/api/office/install', { method: 'POST', body: { confirm: true } }); paint({ phase: 'downloading', done: 0, total: 0 }); startPoll(); }
      catch (e) { status.textContent = e.message; status.className = 'err'; }
    });
    stop.addEventListener('click', () => api('/api/office/cancel', { method: 'POST' }).then(poll).catch(() => {}));
    api('/api/office').then((r) => { paint(r.state); if (RUNNING.includes(r.state.phase)) startPoll(); }).catch(() => {});
    return h('div', { class: 'stack1' }, h('div', { class: 'row' }, go, stop), meter, status);
  }

  function pptxEditor(f) {
    const d = (f.pdf && f.pdf.pptx) || { filename: 'Your document', hasTemplate: false, templateName: '', placeholders: [] };
    const known = new Set(f.questions.map((q) => q.title.toLowerCase()));
    const on = h('input', { type: 'checkbox', role: 'switch', checked: f.pdf.mode === 'pptx' });
    const filename = h('input', { type: 'text', maxlength: '100', value: d.filename, 'aria-label': 'PDF file name' });
    const err = h('p', { class: 'err', role: 'alert', hidden: true });
    const fail = (e) => { err.textContent = e.message; err.hidden = false; };

    const pick = h('input', { type: 'file', accept: '.pptx,' + PPTX_MIME, 'aria-label': 'PowerPoint file' });
    pick.addEventListener('change', async () => {
      err.hidden = true; const file = pick.files[0]; if (!file) return;
      if (!/\.pptx$/i.test(file.name)) { fail(new Error('Choose a PowerPoint file that ends in .pptx. In PowerPoint use File, Save As, PowerPoint Presentation.')); pick.value = ''; return; }
      if (file.size > MAX_PPTX) { fail(new Error('That file is too big. Use a PowerPoint file under 15 MB.')); pick.value = ''; return; }
      try { await uploadPPTX(f.id, file); formsKey = ''; await refresh(); toast('Uploaded ' + file.name); } catch (e) { fail(e); pick.value = ''; }
    });
    const drop = h('button', { class: 'btn sm', type: 'button' }, 'Remove file');
    drop.addEventListener('click', () => busy(drop, 'Removing…', async () => {
      try { await api('/api/forms/' + f.id + '/pdf/pptx/file', { method: 'DELETE' }); formsKey = ''; await refresh(); toast('File removed'); } catch (e) { fail(e); }
    }));

    const found = d.placeholders.map((t) => h('span', { class: 'ph' + (known.has(t.toLowerCase()) ? '' : ' bad') }, '{{' + t + '}}'));
    const unknown = d.placeholders.filter((t) => !known.has(t.toLowerCase()));

    const save = h('button', { class: 'btn', type: 'button' }, 'Save PDF settings');
    save.addEventListener('click', () => busy(save, 'Saving…', async () => {
      err.hidden = true;
      try {
        await api('/api/forms/' + f.id + '/pdf/pptx', { method: 'PUT', body: { filename: filename.value } });
        await setPdfMode(f, 'pptx', on.checked);
        formsKey = ''; await refresh(); toast(on.checked ? 'PDF attachment is on' : 'PDF attachment is off');
      } catch (e) { fail(e); }
    }));

    stopOfficePoll();
    let helpBox = null;
    if (!S.office) {
      const [lead, cmd] = installHelp();
      const again = h('button', { class: 'btn sm', type: 'button' }, 'Check again');
      again.addEventListener('click', () => busy(again, 'Checking…', async () => { await refresh(); if (!S.office) toast('LibreOffice still not found'); }));
      helpBox = h('div', { class: 'warnbox', role: 'status' },
        h('b', {}, 'LibreOffice is needed to make the PDF'),
        S.officeFetch ? h('span', {}, 'It is free and about 350 MB. With your OK, Auto Emailer can download it from libreoffice.org and keep it in its own folder. Nothing else on this computer is changed, and you can remove it later.') : h('span', {}, 'It is free and about 350 MB. Install it yourself, then press “Check again”.'),
        S.officeFetch ? officeFetchBox() : null,
        h('details', {}, h('summary', {}, S.officeFetch ? 'Or install it yourself' : 'How to install it'),
          h('div', { class: 'stack1' },
            h('a', { class: 'btn sm', href: 'https://www.libreoffice.org/download/download-libreoffice/', target: '_blank', rel: 'noopener noreferrer' }, 'Open the LibreOffice download page'),
            h('span', {}, lead), cmd ? h('code', { class: 'cmd' }, cmd) : null,
            h('div', {}, again))));
    }
    const ownCopy = S.office && S.officeOwn ? h('p', { class: 'mut' }, 'LibreOffice was downloaded by Auto Emailer. ',
      h('button', { class: 'btn sm', type: 'button', onclick: (e) => busy(e.target, 'Removing…', async () => {
        if (!confirm('Remove the LibreOffice that Auto Emailer downloaded? PDFs from PowerPoint will stop until it is installed again.')) return;
        try { await api('/api/office', { method: 'DELETE' }); formsKey = ''; await refresh(); toast('Removed'); } catch (e2) { fail(e2); }
      }) }, 'Remove it')) : null;

    return h('div', { class: 'stack1' },
      helpBox, ownCopy,
      h('label', { class: 'sw' }, 'Attach a PDF to each reply', on),
      h('label', { class: 'f' }, 'Your PowerPoint file', h('span', { class: 'help' }, 'A .pptx file under 15 MB. Fonts you use should be installed on this computer, or the PDF will use a similar one.'), pick),
      d.hasTemplate ? h('div', { class: 'row' }, h('span', {}, 'Using: ', h('b', {}, d.templateName)), drop) : null,
      d.hasTemplate ? h('div', { class: 'f' }, 'Answers found in your slides',
        d.placeholders.length ? h('div', { class: 'chips' }, found) : h('span', { class: 'help' }, 'None. Type something like {{Name}} on a slide so each PDF is personal.')) : null,
      unknown.length ? h('p', { class: 'err', role: 'status' }, unknown.map((t) => '{{' + t + '}}').join(', ') + (unknown.length > 1 ? ' do not match any question on this form and will be left blank.' : ' does not match any question on this form and will be left blank.')) : null,
      h('label', { class: 'f' }, 'File name', h('span', { class: 'help' }, 'Answers work here too, for example Certificate - {{Name}}. “.pdf” is added for you.'), filename),
      err, h('div', {}, save));
  }


  // ---- PDF attachment from Google Slides ----
  // The app makes the deck in the person's own Drive, so the narrow "files this app made" permission is enough.
  // Using a deck they already have needs full Drive access, so that part is only shown in Advanced mode.
  async function putFile(url, file, mime) {
    const r = await fetch(url, { method: 'PUT', headers: { Authorization: 'Bearer ' + (sessionStorage.getItem(TK) || ''), 'Content-Type': mime }, body: file });
    let data = null; try { data = await r.json(); } catch (_) { /* no body */ }
    if (r.status === 401) { fatal('This tab’s session has ended. Open Auto Emailer again from the app.'); throw new Error('unauthorized'); }
    if (!r.ok) throw new Error((data && data.error) || 'That file could not be uploaded.');
    return data;
  }

  function slidesEditor(f) {
    const d = (f.pdf && f.pdf.slides) || { filename: 'Your document', hasTemplate: false, name: '', slidesId: '', own: false };
    const err = h('p', { class: 'err', role: 'alert', hidden: true });
    const fail = (e) => { err.textContent = e.message; err.hidden = false; };
    const allow = (full) => (e) => busy(e.currentTarget || e.target, 'Opening Google…', async () => {
      try {
        const r = await api('/api/auth/drive', { method: 'POST', body: { full } });
        window.open(r.url, '_blank', 'noopener'); toast('Finish allowing access in the new tab.');
      } catch (e2) { fail(e2); }
    });
    const done = async (msg) => { formsKey = ''; await refresh(); toast(msg); };

    const filename = h('input', { type: 'text', maxlength: '100', value: d.filename, 'aria-label': 'PDF file name' });
    let link = null, linkBtn = null;
    function advanced() {
      if (!S.developer) return null;
      if (S.driveFull) {
        link = h('input', { type: 'text', placeholder: 'https://docs.google.com/presentation/d/…', 'aria-label': 'Link to a Google Slides deck' });
        linkBtn = h('button', { class: 'btn sm', type: 'button' }, 'Use this deck');
        linkBtn.addEventListener('click', () => busy(linkBtn, 'Checking…', async () => {
          err.hidden = true;
          try { await api('/api/forms/' + f.id + '/pdf/slides', { method: 'PUT', body: { filename: filename.value, link: link.value } }); await done('Deck linked'); } catch (e) { fail(e); }
        }));
      }
      const box = h('details', { class: 'adv' }, h('summary', {}, 'Advanced: use a deck I already have'),
        h('div', { class: 'stack1' },
          h('p', { class: 'mut' }, 'This needs full access to your Google Drive, not just files this app made.'),
          S.driveFull ? h('div', { class: 'f' }, 'Link to the deck', link, h('div', {}, linkBtn))
            : h('div', {}, h('button', { class: 'btn sm', type: 'button', onclick: allow(true) }, 'Allow full Google Drive access'))));
      box.open = S.driveFull; // after allowing, the panel is rebuilt: keep this part open so the link box is there
      return box;
    }

    if (!S.driveFile) {
      return h('div', { class: 'stack1' },
        h('div', { class: 'warnbox', role: 'status' },
          h('b', {}, 'Allow Google Drive access'),
          h('span', {}, 'Auto Emailer will make one Slides file in your Drive for this. For each reply it copies that file, fills in the answers, saves a PDF, and deletes the copy. It can only see files it made itself, never the rest of your Drive.'),
          h('div', {}, h('button', { class: 'btn', type: 'button', onclick: allow(false) }, 'Allow Google Drive access'))),
        advanced(), err);
    }

    const on = h('input', { type: 'checkbox', role: 'switch', checked: f.pdf.mode === 'slides' });
    const create = h('button', { class: 'btn', type: 'button' }, 'Create my Slides template');
    create.addEventListener('click', () => busy(create, 'Creating…', async () => {
      err.hidden = true;
      try { await api('/api/forms/' + f.id + '/pdf/slides/create', { method: 'POST' }); await done('Template created in your Google Drive'); } catch (e) { fail(e); }
    }));
    const pick = h('input', { type: 'file', accept: '.pptx,' + PPTX_MIME, 'aria-label': 'PowerPoint file to import' });
    pick.addEventListener('change', async () => {
      err.hidden = true; const file = pick.files[0]; if (!file) return;
      if (!/\.pptx$/i.test(file.name)) { fail(new Error('Choose a PowerPoint file that ends in .pptx.')); pick.value = ''; return; }
      if (file.size > MAX_PPTX) { fail(new Error('That file is too big. Use a PowerPoint file under 15 MB.')); pick.value = ''; return; }
      try { await putFile('/api/forms/' + f.id + '/pdf/slides/import?name=' + encodeURIComponent(file.name), file, PPTX_MIME); await done('Imported into Google Slides'); } catch (e) { fail(e); pick.value = ''; }
    });

    const unlink = h('button', { class: 'btn sm', type: 'button' }, 'Stop using this deck');
    unlink.addEventListener('click', () => busy(unlink, 'Removing…', async () => {
      try { await api('/api/forms/' + f.id + '/pdf/slides', { method: 'DELETE' }); await done('Deck unlinked. It is still in your Google Drive.'); } catch (e) { fail(e); }
    }));
    const save = h('button', { class: 'btn', type: 'button' }, 'Save PDF settings');
    save.addEventListener('click', () => busy(save, 'Saving…', async () => {
      err.hidden = true;
      try {
        await api('/api/forms/' + f.id + '/pdf/slides', { method: 'PUT', body: { filename: filename.value } });
        await setPdfMode(f, 'slides', on.checked);
        await done(on.checked ? 'PDF attachment is on' : 'PDF attachment is off');
      } catch (e) { fail(e); }
    }));

    const chips = f.questions.map((q) => h('span', { class: 'ph' }, '{{' + q.title + '}}'));
    return h('div', { class: 'stack1' },
      d.hasTemplate
        ? h('div', { class: 'stack1' },
            h('div', { class: 'row' }, h('span', {}, 'Your template: ', h('b', {}, d.name || 'Google Slides deck')),
              h('a', { class: 'btn sm', href: 'https://docs.google.com/presentation/d/' + encodeURIComponent(d.slidesId) + '/edit', target: '_blank', rel: 'noopener noreferrer' }, 'Open in Google Slides'), unlink),
            h('div', { class: 'f' }, 'Type these in your slides to fill in each person’s answer', h('div', { class: 'chips' }, chips)),
            h('label', { class: 'sw' }, 'Attach a PDF to each reply', on),
            h('label', { class: 'f' }, 'File name', h('span', { class: 'help' }, 'Answers work here too, for example Certificate - {{Name}}. “.pdf” is added for you.'), filename),
            h('div', {}, save))
        : h('div', { class: 'stack1' },
            h('p', { class: 'mut' }, 'Start from a ready template, or bring a PowerPoint you already made. Either way it becomes a Google Slides file in your Drive that you can edit.'),
            h('div', {}, create),
            h('label', { class: 'f' }, 'Or import a PowerPoint file into Google Slides', h('span', { class: 'help' }, 'A .pptx file under 15 MB. Google converts it, so some fancy effects may change.'), pick)),
      advanced(),
      err);
  }

  function formPanel(f) {
    const recip = h('select', { id: 'r' + f.id, 'aria-describedby': 'rh' + f.id },
      h('option', { value: '', disabled: true, selected: !f.recipientQuestionId }, 'Choose a question…'),
      f.questions.map((q) => h('option', { value: q.id, title: q.title, selected: q.id === f.recipientQuestionId }, shorten(q.title))),
      h('option', { value: '__respondent__', selected: f.recipientQuestionId === '__respondent__' }, 'The email the form collected automatically'));
    const subject = h('input', { type: 'text', id: 's' + f.id, value: f.subject, maxlength: '200' });
    const body = h('textarea', { id: 'b' + f.id }, f.body);
    const on = h('input', { type: 'checkbox', role: 'switch', checked: !f.paused });
    const pSub = h('div', {}), pBody = h('p', {});
    const preview = h('div', { class: 'mail', 'aria-live': 'polite' }, pSub, pBody);
    const err = h('p', { class: 'err', role: 'alert', hidden: true });
    const known = new Set(f.questions.map((q) => q.title.toLowerCase()));
    const show = (t) => t.replace(TOKEN_RE, (m, name) => known.has(name.trim().toLowerCase()) ? '[' + name.trim() + ']' : m);
    const refreshPreview = () => { pSub.textContent = 'Subject: ' + show(subject.value); pBody.textContent = show(body.value); };
    subject.addEventListener('input', refreshPreview); body.addEventListener('input', refreshPreview); refreshPreview();

    const chips = fieldChips(f.questions.map((q) => q.title), (t) => { insertAnswer(body, t); refreshPreview(); });

    const save = h('button', { class: 'btn pri' }, 'Save');
    save.addEventListener('click', () => busy(save, 'Saving…', async () => {
      err.hidden = true; body.removeAttribute('aria-invalid');
      try {
        await api('/api/forms/' + f.id, { method: 'PUT', body: { recipientQuestionId: recip.value, paused: !on.checked, subject: subject.value, body: body.value } });
        formsKey = ''; await refresh(); toast('Saved');
      } catch (e) { err.textContent = e.message; err.hidden = false; body.setAttribute('aria-invalid', 'true'); }
    }));
    const test = h('button', { class: 'btn' }, 'Send test to me');
    test.addEventListener('click', () => busy(test, 'Sending…', async () => {
      const r = await api('/api/forms/' + f.id + '/test', { method: 'POST' }); toast('Test sent to ' + r.sentTo);
    }));
    const del = h('button', { class: 'btn danger' }, 'Remove form');
    del.addEventListener('click', () => busy(del, 'Removing…', async () => {
      if (!confirm('Remove “' + f.title + '” and its saved responses from this app? Your Google Form is not touched.')) return;
      await api('/api/forms/' + f.id, { method: 'DELETE' }); formsKey = ''; await refresh();
    }));

    return h('section', { class: 'panel' },
      h('div', { class: 'row split' }, h('h2', {}, f.title), h('label', { class: 'sw' }, 'Auto-reply on', on)),
      f.lastError ? h('p', { class: 'err', role: 'alert' }, 'Last check failed: ' + f.lastError) : null,
      h('label', { class: 'f' }, 'Which question holds the person’s email?', h('span', { class: 'help', id: 'rh' + f.id }, 'The reply goes only to this address. The form needs a question that asks for an email address, or “Collect email addresses” turned on in its settings.'), recip),
      emailTemplatePicker(f, subject, body),
      h('label', { class: 'f' }, 'Subject', subject),
      h('label', { class: 'f' }, 'Message', h('span', { class: 'help' }, 'Use the buttons below to drop in a person’s answer.'), body),
      chips,
      err,
      h('div', {}, h('h3', {}, 'Preview'), preview),
      pdfSection(f),
      h('div', { class: 'row' }, save, test, del));
  }


  // ---- rules ----
  const OPS = [['is', 'is'], ['isnot', 'is not'], ['contains', 'contains']];
  const rd = { formId: null, list: [], key: '', dirty: false };
  const blankRule = (f) => ({ questionId: f.questions[0] ? f.questions[0].id : '', op: 'is', value: '', subject: f.subject, body: f.body });

  function renderRules(force) {
    if (!S.connected) return;
    if (!S.forms.length) { rd.key = ''; $('#rules').replaceChildren(h('div', { class: 'head' }, h('div', {}, h('h1', { id: 'h-rules' }, 'Rules'))), h('div', { class: 'panel' }, h('div', { class: 'empty' }, 'Add a form first. Then you can send different emails depending on the answers.'))); return; }
    if (!S.forms.some((f) => f.id === rd.formId)) { rd.formId = S.forms[0].id; force = true; }
    const f = S.forms.find((x) => x.id === rd.formId);
    const key = rd.formId + '|' + S.forms.map((x) => x.id + ':' + x.questions.length).join(',');
    // Never rebuild while the person has unsaved edits; the 5-second refresh must not wipe them.
    if (!force && (rd.dirty || key === rd.key)) return;
    rd.key = key; rd.dirty = false; rd.list = f.rules.map((r) => ({ ...r }));
    drawRules(f);
  }

  function drawRules(f) {
    const box = $('#rules');
    const picker = S.forms.length > 1 ? h('label', { class: 'f' }, 'Form', h('select', { 'aria-label': 'Form', onchange: (e) => { rd.formId = Number(e.target.value); renderRules(true); } },
      S.forms.map((x) => h('option', { value: x.id, selected: x.id === rd.formId }, x.title)))) : null;
    const mark = () => { rd.dirty = true; };
    const rows = rd.list.map((r, i) => ruleRow(f, r, i, mark));
    const err = h('p', { class: 'err', role: 'alert', hidden: true });
    const save = h('button', { class: 'btn pri' }, 'Save rules');
    save.addEventListener('click', () => busy(save, 'Saving…', async () => {
      err.hidden = true;
      for (const [i, r] of rd.list.entries()) if (!r.value.trim()) { err.textContent = 'Rule ' + (i + 1) + ': type the answer to match, for example Premium.'; err.hidden = false; return; }
      try {
        await api('/api/forms/' + f.id + '/rules', { method: 'PUT', body: { rules: rd.list.map(({ questionId, op, value, subject, body }) => ({ id: 0, questionId, op, value, subject, body })) } });
        rd.dirty = false; formsKey = ''; await refresh(); renderRules(true); toast('Rules saved. They apply to the next response');
      } catch (e) { err.textContent = e.message; err.hidden = false; }
    }));
    const add = h('button', { class: 'btn', onclick: () => { rd.list.push(blankRule(f)); mark(); drawRules(f); const last = $('#rules .rule:last-of-type input[type=text]'); if (last) last.focus(); } }, 'Add a rule');
    box.replaceChildren(...[
      h('div', { class: 'head' }, h('div', {}, h('h1', { id: 'h-rules' }, 'Rules'), h('p', { class: 'mut' }, 'Choose which email each person gets. Rules run top to bottom and the first match wins.'))),
      picker ? h('div', { class: 'stack' }, picker) : null,
      h('div', { class: 'panel flush' },
        rows.length ? rows : h('div', { class: 'empty' }, 'No rules yet. Everyone gets the main email.'),
        h('div', { class: 'rest' }, h('span', { class: 'w' }, 'Otherwise, send'), h('span', {}, 'the main email “' + f.subject + '”'),
          h('button', { class: 'btn sm', onclick: () => { view = 'forms'; showView(); } }, 'Edit main email'))),
      err,
      h('div', { class: 'row' }, add, save)].filter(Boolean));
  }

  function ruleRow(f, r, i, mark) {
    const q = h('select', { 'aria-label': 'Question' }, f.questions.map((x) => h('option', { value: x.id, title: x.title, selected: x.id === r.questionId }, shorten(x.title))));
    const op = h('select', { class: 'cond', 'aria-label': 'Condition' }, OPS.map(([v, l]) => h('option', { value: v, selected: v === r.op }, l)));
    const val = h('input', { type: 'text', 'aria-label': 'Answer', value: r.value, maxlength: '200', placeholder: 'For example Premium' });
    const sub = h('input', { type: 'text', value: r.subject, maxlength: '200', 'aria-label': 'Subject for this rule' });
    const body = h('textarea', { 'aria-label': 'Message for this rule' }, r.body);
    q.addEventListener('change', () => { r.questionId = q.value; mark(); }); op.addEventListener('change', () => { r.op = op.value; mark(); });
    val.addEventListener('input', () => { r.value = val.value; mark(); }); sub.addEventListener('input', () => { r.subject = sub.value; mark(); }); body.addEventListener('input', () => { r.body = body.value; mark(); });
    const chips = fieldChips(f.questions.map((x) => x.title), (t) => { insertAnswer(body, t); r.body = body.value; mark(); });
    const move = (d) => () => { const j = i + d; if (j < 0 || j >= rd.list.length) return; [rd.list[i], rd.list[j]] = [rd.list[j], rd.list[i]]; mark(); drawRules(f); };
    return h('div', { class: 'rule' },
      h('div', { class: 'rline' }, h('span', { class: 'w' }, 'If'), q, op, val),
      h('details', {}, h('summary', {}, 'Email sent for this rule'),
        h('div', {}, h('label', { class: 'f' }, 'Subject', sub), h('label', { class: 'f' }, 'Message', body), chips)),
      h('div', { class: 'rtools' },
        h('button', { class: 'btn sm', disabled: i === 0, 'aria-label': 'Move rule ' + (i + 1) + ' up', onclick: move(-1) }, 'Move up'),
        h('button', { class: 'btn sm', disabled: i === rd.list.length - 1, 'aria-label': 'Move rule ' + (i + 1) + ' down', onclick: move(1) }, 'Move down'),
        h('button', { class: 'btn sm danger', 'aria-label': 'Remove rule ' + (i + 1), onclick: () => { rd.list.splice(i, 1); mark(); drawRules(f); } }, 'Remove')));
  }


  // ---- health ----
  const hv = { data: null, built: false, sum: null, list: null, inc: null };
  function renderBadge() {
    const b = $('#hbadge'); if (!b) return;
    const n = S.problems || 0; b.hidden = !n; b.textContent = n + (n === 1 ? ' problem' : ' problems');
  }
  async function loadHealth() {
    try { hv.data = await api('/api/health'); } catch (_) { return; }
    if (!hv.built) buildHealth();
    drawHealth();
  }
  const fmtDur = (sec) => sec < 90 ? 'under a minute' : sec < 5400 ? Math.round(sec / 60) + ' minutes' : sec < 172800 ? Math.round(sec / 3600) + ' hours' : Math.round(sec / 86400) + ' days';
  const fmtDay = (sec) => new Date(sec * 1000).toLocaleDateString(undefined, { month: 'short', day: 'numeric' });

  function buildHealth() {
    hv.built = true;
    hv.sum = h('div', { class: 'allok', role: 'status' }); hv.list = h('div', { class: 'panel flush' }); hv.inc = h('tbody', {});
    const to = h('input', { type: 'text', id: 'alertto', autocomplete: 'off', value: hv.data.alertEmail, 'aria-describedby': 'alert-help' });
    const fails = h('select', { id: 'fails' }, [1, 2, 3].map((n) => h('option', { value: n, selected: n === hv.data.failsToDown }, n === 1 ? '1 failed check' : n + ' failed checks in a row')));
    const err = h('p', { class: 'err', role: 'alert', hidden: true });
    const save = async () => api('/api/health/settings', { method: 'PUT', body: { alertEmail: to.value, failsToDown: Number(fails.value) } });
    const saveBtn = h('button', { class: 'btn pri' }, 'Save');
    saveBtn.addEventListener('click', () => busy(saveBtn, 'Saving…', async () => { err.hidden = true; try { await save(); toast('Alert settings saved'); } catch (e) { err.textContent = e.message; err.hidden = false; } }));
    const testBtn = h('button', { class: 'btn' }, 'Send a test alert');
    testBtn.addEventListener('click', () => busy(testBtn, 'Sending…', async () => { err.hidden = true; try { await save(); const r = await api('/api/health/test-alert', { method: 'POST' }); toast('Test alert sent to ' + r.sentTo); } catch (e) { err.textContent = e.message; err.hidden = false; } }));
    $('#health').replaceChildren(
      h('div', { class: 'head' }, h('div', {}, h('h1', { id: 'h-health' }, 'Health'))),
      hv.sum,
      h('p', { class: 'mut' }, 'The app checks itself every 5 minutes. A check is marked down only after it fails several times in a row (you choose how many below), so one slow answer won’t raise an alarm.'),
      h('p', { class: 'mut' }, 'Uptime over the past 90 days'),
      hv.list,
      h('h2', { class: 'h2s' }, 'Recent problems'),
      h('div', { class: 'panel scroll' }, h('table', {}, h('thead', {}, h('tr', {}, ['When', 'Check', 'What happened', 'How long'].map((t) => h('th', {}, t)))), hv.inc)),
      h('h2', { class: 'h2s' }, 'Alerts'),
      h('div', { class: 'panel acard' },
        h('label', { class: 'f' }, 'Email me when a check goes down or recovers', h('span', { class: 'help', id: 'alert-help' }, 'Leave empty for no alerts. If Gmail is what broke, Gmail can’t send this alert. You will still see it here and in the sidebar.'), to),
        h('label', { class: 'f' }, 'Mark a check down after', fails), err,
        h('div', { class: 'row' }, saveBtn, testBtn)));
  }

  function drawHealth() {
    const { checks, incidents, labels } = hv.data;
    const down = checks.filter((c) => c.down);
    hv.sum.classList.toggle('bad', down.length > 0);
    hv.sum.textContent = down.length ? (down.length === 1 ? labels[down[0].key] + ' is down' : down.length + ' checks are down') : 'All systems operational';
    hv.list.replaceChildren(...checks.map((c) => {
      const bars = c.days.map((d) => h('i', { class: 'd ' + (d.pct < 0 ? 'na' : d.pct >= 99 ? 'ok' : d.pct >= 95 ? 'warn' : 'bad'), title: d.date + ': ' + (d.pct < 0 ? 'no data' : d.pct.toFixed(1) + '%') }));
      return h('div', { class: 'hrow' },
        h('div', { class: 'htop' }, h('span', {}, h('b', {}, labels[c.key])), h('span', {}, h('b', { class: 'st ' + (c.down ? 'dn' : 'ok') }, c.down ? 'Down' : c.uptime < 0 ? 'No data yet' : 'Operational'))),
        c.down ? h('p', { class: 'err' }, c.detail) : null,
        h('div', { class: 'days', 'aria-hidden': 'true' }, bars),
        h('div', { class: 'f90' }, h('span', {}, '90 days ago'), h('i', {}), h('span', {}, c.uptime < 0 ? 'No data yet' : c.uptime.toFixed(2) + ' % uptime'), h('i', {}), h('span', {}, 'Today')));
    }));
    hv.inc.replaceChildren(...(incidents.length ? incidents.map((i) => h('tr', {},
      h('td', { class: 't' }, fmtDay(i.started)), h('td', {}, labels[i.check] || i.check), h('td', {}, i.detail), h('td', {}, i.ended ? fmtDur(i.ended - i.started) : 'Still down')))
      : [h('tr', {}, h('td', { colspan: '4', class: 'mut' }, 'No problems so far.'))]));
  }


  // ---- plugins ----
  const PERM = { 'read:answers': 'Read each person’s answers', 'modify:email': 'Change the subject and message before it is sent (never the recipient)', attach: 'Add attachments to the email' };
  const HK = { onResponse: 'When a response arrives', beforeSend: 'Before each email is sent', afterSend: 'After each email is sent' };
  const permText = (p) => p.startsWith('net:') ? 'Send data to ' + p.slice(4) : (PERM[p] || p);
  const PSTAT = { ok: ['Approved', 's-sent', 'ok'], new: ['Needs approval', 's-skipped', 'skip'], changed: ['Changed, approval removed', 's-failed', 'bad'] };
  const SAMPLE = '// permissions: read:answers\nfunction onResponse(ctx) {\n  log(\'New response from \' + ctx.answers.Name);\n}';
  const pv = { list: [], cur: null, edit: null, adding: false, loaded: false };

  async function loadPlugins() {
    try { pv.list = await api('/api/plugins'); } catch (_) { return; }
    pv.loaded = true; drawPlugins();
    if (S && S.pluginCount !== pv.list.length) { S.pluginCount = pv.list.length; formsKey = ''; showView(); renderForms(); }
  }
  const permList = (perms) => h('ul', { class: 'perm' }, perms.map((x) => h('li', { class: x.startsWith('net:') ? 'risk' : '' }, permText(x), x.startsWith('net:') ? ' (your data leaves this computer)' : '')));

  function drawPlugins() {
    const rows = pv.list.map((p) => {
      const [label, cls, ic] = PSTAT[p.status];
      const sw = h('input', { type: 'checkbox', 'aria-label': 'Turn on ' + p.name, checked: p.enabled, disabled: p.status !== 'ok' });
      sw.addEventListener('change', async () => {
        try { await api('/api/plugins/' + p.id + '/enabled', { method: 'PUT', body: { enabled: sw.checked } }); toast(p.name + (sw.checked ? ' is on' : ' is off')); }
        catch (e) { toast(e.message); }
        loadPlugins();
      });
      return h('tr', {},
        h('td', {}, h('b', {}, p.name), h('span', { class: 'why' }, p.description), p.lastError ? h('span', { class: 'why err' }, p.lastError) : null),
        h('td', {}, p.hooks.map((x) => HK[x]).join(', ')),
        h('td', {}, permList(p.permissions)),
        h('td', {}, h('span', { class: 'pill ' + cls }, icon(ic), label)),
        h('td', {}, h('label', { class: 'sw' }, sw)),
        h('td', {}, h('button', { class: 'btn sm', onclick: () => { pv.cur = p.id; pv.adding = false; drawPlugins(); $('#prev') && $('#prev').scrollIntoView({ behavior: 'smooth', block: 'nearest' }); } }, 'Review')));
    });
    $('#plugins').replaceChildren(...[
      h('div', { class: 'head' }, h('div', {}, h('h1', { id: 'h-plug' }, 'Plugins'),
        h('p', { class: 'mut' }, 'For developers. A plugin is a small script that runs when a response arrives or an email is sent. Most people never need one.')),
        h('button', { class: 'btn pri', onclick: () => { pv.adding = !pv.adding; pv.edit = null; pv.cur = null; drawPlugins(); const n = $('#pname'); if (n) n.focus(); } }, 'Add a plugin')),
      h('p', { class: 'mut pnote' }, 'Plugins run in a sandbox and can only do what they list. They can’t read your files, passwords or Google sign-in, and they can never change who an email goes to. Nobody reviews them for you: you approve each one yourself, and any change to the code removes that approval.'),
      pv.adding ? pluginForm() : null,
      h('div', { class: 'panel scroll' }, pv.list.length
        ? h('table', {}, h('thead', {}, h('tr', {}, ['Plugin', 'When it runs', 'What it can do', 'Status', 'On', ''].map((t) => h('th', {}, t)))), h('tbody', {}, rows))
        : h('div', { class: 'empty' }, 'No plugins yet.')),
      pv.cur !== null ? reviewPanel() : null].filter(Boolean));
  }

  function pluginForm() {
    const editing = pv.edit !== null ? pv.list.find((p) => p.id === pv.edit) : null;
    const name = h('input', { type: 'text', id: 'pname', value: editing ? editing.name : '', maxlength: '80', 'aria-describedby': 'e-name' });
    const code = h('textarea', { class: 'code', id: 'pcode', spellcheck: 'false', 'aria-describedby': 'e-code' }, editing ? editing.code : SAMPLE);
    const eName = h('p', { class: 'err', id: 'e-name', hidden: true }), eCode = h('p', { class: 'err', id: 'e-code', hidden: true });
    const btn = h('button', { class: 'btn pri' }, editing ? 'Save changes' : 'Add plugin');
    btn.addEventListener('click', () => busy(btn, 'Saving…', async () => {
      eName.hidden = eCode.hidden = true; name.removeAttribute('aria-invalid'); code.removeAttribute('aria-invalid');
      try {
        const body = { name: name.value, code: code.value };
        const r = editing ? await api('/api/plugins/' + editing.id, { method: 'PUT', body }) : await api('/api/plugins', { method: 'POST', body });
        pv.adding = false; pv.edit = null; await loadPlugins(); pv.cur = r.id; drawPlugins();
        toast(editing ? 'Saved. Approval was removed, so review it again' : 'Added. It will not run until you approve it');
      } catch (e) {
        const el = /name/i.test(e.message) && !/permission|function/i.test(e.message) ? eName : eCode;
        el.textContent = e.message; el.hidden = false; (el === eName ? name : code).setAttribute('aria-invalid', 'true');
      }
    }));
    return h('div', { class: 'panel acard pwide' },
      h('label', { class: 'f' }, 'Name', name), eName,
      h('label', { class: 'f' }, 'Plugin code', h('span', { class: 'help' }, 'The first line lists what it may do, for example // permissions: read:answers, attach'), code), eCode,
      h('div', { class: 'row' }, btn, h('button', { class: 'btn', onclick: () => { pv.adding = false; pv.edit = null; drawPlugins(); } }, 'Cancel')));
  }

  function reviewPanel() {
    const p = pv.list.find((x) => x.id === pv.cur); if (!p) return null;
    const lines = p.code.split('\n');
    const old = p.approvedCode ? p.approvedCode.split('\n') : null;
    const oldSet = new Set(old || []), newSet = new Set(lines);
    const code = h('pre', { class: 'code', tabindex: '0', 'aria-label': 'Plugin code' });
    if (old) { // show what changed since approval: removed lines in red, new lines in green
      old.filter((l) => !newSet.has(l)).forEach((l) => code.append(h('span', { class: 'del' }, '− ' + l)));
      lines.forEach((l) => code.append(h('span', { class: oldSet.has(l) ? '' : 'add' }, (oldSet.has(l) ? '  ' : '+ ') + l)));
    } else lines.forEach((l) => code.append(h('span', {}, '  ' + l)));
    const read = h('input', { type: 'checkbox', id: 'pread' });
    const approve = h('button', { class: 'btn pri', disabled: true }, 'Approve this code');
    // A plugin that sends data out needs each domain typed, so approval cannot be a reflex click.
    const hosts = p.permissions.filter((x) => x.startsWith('net:')).map((x) => x.slice(4));
    const typed = hosts.map((host) => h('input', { type: 'text', autocomplete: 'off', spellcheck: 'false', 'aria-label': 'Type ' + host + ' to confirm', placeholder: host }));
    const ready = () => { approve.disabled = !read.checked || typed.some((inp, i) => inp.value.trim().toLowerCase() !== hosts[i].toLowerCase()); };
    read.addEventListener('change', ready); typed.forEach((inp) => inp.addEventListener('input', ready));
    approve.addEventListener('click', () => busy(approve, 'Approving…', async () => {
      await api('/api/plugins/' + p.id + '/approve', { method: 'POST', body: { fingerprint: p.fingerprint, hosts: typed.map((i) => i.value) } });
      await loadPlugins(); toast('Approved. Fingerprint saved: ' + p.fingerprint.slice(0, 16));
    }));
    const reject = h('button', { class: 'btn' }, 'Reject');
    reject.addEventListener('click', () => busy(reject, 'Rejecting…', async () => { await api('/api/plugins/' + p.id + '/reject', { method: 'POST' }); await loadPlugins(); toast('Rejected. This plugin will not run'); }));
    const del = h('button', { class: 'btn danger' }, 'Delete');
    del.addEventListener('click', () => busy(del, 'Deleting…', async () => {
      if (!confirm('Delete “' + p.name + '”?')) return;
      await api('/api/plugins/' + p.id, { method: 'DELETE' }); pv.cur = null; await loadPlugins(); }));
    const desc = p.status === 'changed' ? 'The code changed after you approved it, so approval was removed. Check the highlighted lines.'
      : p.status === 'new' ? 'You have not approved this plugin yet. It will not run until you do.' : 'Approved. Fingerprint ' + p.fingerprint.slice(0, 16) + '.';
    return h('div', { class: 'panel acard pwide mt20', id: 'prev' },
      h('div', {}, h('h2', {}, p.name), h('p', { class: 'mut mt6' }, desc)),
      h('div', {}, h('h3', { class: 'mb6' }, 'This plugin can'), permList(p.permissions)),
      h('div', {}, h('h3', { class: 'mb6' }, 'Code'), code, h('p', { class: 'mut small' }, 'SHA-256 fingerprint of this code: ' + p.fingerprint.slice(0, 16) + '…')),
      p.status !== 'ok' && hosts.length ? h('div', { class: 'warnbox' }, h('b', {}, 'This plugin sends people’s data off this computer.'),
        h('p', {}, 'Anything it can read (' + (p.permissions.includes('read:answers') ? 'form answers, including names and email addresses' : 'what its permissions allow') + ') can be posted to the address' + (hosts.length > 1 ? 'es' : '') + ' below. Only continue if you trust that service. To confirm, type ' + (hosts.length > 1 ? 'each domain' : 'the domain') + ':'),
        h('div', { class: 'stack1' }, typed)) : null,
      p.status === 'ok' ? null : h('label', { class: 'chk', for: 'pread' }, read, 'I read this code and I trust whoever wrote it'),
      h('div', { class: 'foot' },
        h('span', { class: 'row' }, h('button', { class: 'btn', onclick: () => { pv.cur = null; drawPlugins(); } }, 'Close'), h('button', { class: 'btn', onclick: () => { pv.edit = p.id; pv.adding = true; drawPlugins(); } }, 'Edit code'), del),
        h('span', { class: 'row' }, reject, p.status === 'ok' ? null : approve)));
  }

  // ---- activity ----
  const SI = { sent: 'ok', failed: 'bad', skipped: 'skip', pending: 'clock', sending: 'clock' };
  const startOfToday = () => { const d = new Date(); d.setHours(0, 0, 0, 0); return d.getTime() / 1000; };
  // A cell that starts with = + - @ would run as a formula in Excel, so it gets a leading apostrophe.
  const csvCell = (v) => { let t = String(v ?? ''); if (/^[=+\-@\t\r]/.test(t)) t = "'" + t; return '"' + t.replace(/"/g, '""') + '"'; };
  function exportCsv() {
    const head = ['Time', 'Form', 'Sent to', 'Email subject', 'Status', 'Note'];
    const lines = [head.map(csvCell).join(',')].concat(sends.map((r) =>
      [r.updatedAt ? new Date(r.updatedAt * 1000).toISOString() : '', r.form, r.to, r.subject, r.status, r.error].map(csvCell).join(',')));
    const url = URL.createObjectURL(new Blob(['﻿' + lines.join('\r\n')], { type: 'text/csv;charset=utf-8' }));
    const a = h('a', { href: url, download: 'activity.csv' }); document.body.append(a); a.click(); a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
    toast('Saved activity.csv to your Downloads folder');
  }

  function fixRow(r) {
    const err = h('p', { class: 'err', role: 'alert', hidden: true });
    const input = h('input', { type: 'text', inputmode: 'email', maxlength: '254', autocomplete: 'off', placeholder: 'name@example.com', value: fixing.value, 'aria-label': 'Correct email address' });
    input.addEventListener('input', () => { fixing.value = input.value; input.removeAttribute('aria-invalid'); });
    const go = h('button', { class: 'btn pri sm', type: 'button' }, 'Send to this address');
    const close = () => { fixing = { id: null, value: '' }; renderActivity(true); };
    go.addEventListener('click', () => busy(go, 'Sending…', async () => {
      err.hidden = true;
      try { const res = await api('/api/sends/' + r.id + '/resend-to', { method: 'POST', body: { to: input.value } }); fixing = { id: null, value: '' }; toast('Queued to send to ' + res.to); await refresh(); }
      catch (e) { err.textContent = e.message; err.hidden = false; input.setAttribute('aria-invalid', 'true'); input.focus(); }
    }));
    input.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); go.click(); } else if (e.key === 'Escape') close(); });
    setTimeout(() => input.focus(), 0);
    return h('tr', { class: 'fixrow' }, h('td', { colspan: '4' }, h('div', { class: 'fixbox' },
      h('label', { class: 'f' }, r.status === 'skipped' ? 'This email was not sent. Type the correct address:' : 'Send this email to a different address:', input),
      h('div', { class: 'row' }, go, h('button', { class: 'btn sm', type: 'button', onclick: close }, 'Cancel')), err)));
  }

  function renderActivity(force) {
    const a = $('#activity'); if (!S.connected) return;
    if (fixing.id !== null && !force) return; // the 5-second refresh must not wipe an address being typed
    const t0 = startOfToday();
    const today = (k) => sends.filter((r) => r.status === k && r.updatedAt >= t0).length;
    const queued = sends.some((r) => r.status === 'pending' || r.status === 'sending');
    const kinds = ['all', 'sent', 'failed', 'skipped'].concat(queued ? ['pending'] : []);
    if (!kinds.includes(filter)) filter = 'all';
    const tabs = h('div', { class: 'tabs', role: 'tablist', 'aria-label': 'Filter by status' },
      kinds.map((k) => h('button', { class: 'tab', role: 'tab', 'aria-selected': String(filter === k), onclick: () => { filter = k; fixing = { id: null, value: '' }; renderActivity(true); } }, k[0].toUpperCase() + k.slice(1))));
    const rows = sends.filter((r) => filter === 'all' || r.status === filter || (filter === 'pending' && r.status === 'sending'));
    const body = rows.flatMap((r) => {
      const canFix = r.status === 'failed' || r.status === 'skipped';
      const open = () => { fixing = { id: r.id, value: r.to && !r.to.endsWith('…') && r.status === 'failed' ? r.to : '' }; renderActivity(true); };
      const tr = h('tr', {},
        h('td', { class: 't' }, fmt(r.updatedAt)),
        h('td', {}, r.to || h('span', { class: 'mut' }, '(no email given)'), r.fixedFrom ? h('span', { class: 'why' }, 'Address fixed. It was ' + r.fixedFrom) : null),
        h('td', {}, r.subject || h('span', { class: 'mut' }, 'None')),
        h('td', {}, h('span', { class: 'pill s-' + r.status }, icon(SI[r.status] || 'clock'), r.status[0].toUpperCase() + r.status.slice(1)), r.error ? h('span', { class: 'why' }, r.error) : null,
          canFix ? h('div', { class: 'acts' },
            r.status === 'failed' ? h('button', { class: 'btn sm', onclick: (e) => busy(e.target, 'Sending…', async () => { await api('/api/sends/' + r.id + '/resend', { method: 'POST' }); toast('Queued to send again'); await refresh(); }) }, 'Resend') : null,
            h('button', { class: 'btn sm ghost', onclick: open }, 'Fix address')) : null));
      return fixing.id === r.id ? [tr, fixRow(r)] : [tr];
    });
    const pct = S.dailyLimit ? Math.min(100, Math.round(S.dailySent * 100 / S.dailyLimit)) : 0;
    const fill = h('i', {}); fill.style.width = pct + '%';
    const bar = h('div', { class: 'bar', role: 'progressbar', 'aria-valuenow': String(S.dailySent), 'aria-valuemin': '0', 'aria-valuemax': String(S.dailyLimit), 'aria-label': 'Emails sent today' }, fill);
    const names = S.forms.map((f) => f.title);
    const sub = names.length === 1 ? 'Every reply this app has sent for ' + names[0] + ', newest first.' : 'Every reply this app has sent, newest first.';
    a.replaceChildren(
      h('div', { class: 'head' }, h('div', {}, h('h1', { id: 'h-act' }, 'Activity'), h('p', { class: 'mut' }, sub)),
        h('div', { class: 'row' },
          h('button', { class: 'btn', onclick: startWizard }, 'Add a form'),
          h('button', { class: 'btn', onclick: exportCsv }, 'Export CSV'),
          h('button', { class: 'btn', onclick: (e) => busy(e.target, 'Checking…', async () => { await api('/api/poll', { method: 'POST' }); await new Promise((r) => setTimeout(r, 1500)); await refresh(); }) }, 'Check now'))),
      h('div', { class: 'sum' },
        h('p', {}, h('b', {}, S.dailySent), ' sent today, ', h('b', {}, today('failed')), ' failed, ', h('b', {}, today('skipped')), ' skipped'),
        h('div', { class: 'meter' }, h('div', { class: 'top' }, h('span', {}, 'Daily sending limit'), h('span', {}, S.dailySent + ' of ' + S.dailyLimit)), bar)),
      tabs,
      h('div', { class: 'panel flush' }, rows.length
        ? h('div', { class: 'scroll' }, h('table', {}, h('thead', {}, h('tr', {}, ['Time', 'Sent to', 'Email', 'Status'].map((t) => h('th', {}, t)))), h('tbody', {}, body)))
        : h('div', { class: 'empty' }, 'Nothing here. Replies show up as people fill in your form.')));
  }

  async function refresh() {
    try { S = await api('/api/status'); sends = S.connected ? await api('/api/sends?limit=200') : []; TEMPLATES = S.connected ? await api('/api/pdf-templates') : []; EMAIL_TEMPLATES = S.connected ? await api('/api/email-templates') : []; }
    catch (_) { return; }
    renderTop(); renderForms(); renderActivity(); renderRules(); showView(); renderSetup(); renderBadge(); if (view === 'health') loadHealth();
  }

  if (!sessionStorage.getItem(TK)) { document.addEventListener('DOMContentLoaded', () => fatal('Open Auto Emailer from the app so it can give this tab its key.')); return; }
  document.addEventListener('DOMContentLoaded', () => { build(); refresh(); setInterval(refresh, 5000); });
})();
