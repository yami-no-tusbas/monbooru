(function () {
  'use strict';
  const dialog = document.getElementById('monloader-blacklist-dialog');
  const form = dialog.querySelector('form');
  const tag = form.elements.tag;
  const global = form.elements.global;
  const submit = form.querySelector('button[type="submit"]');
  const flash = dialog.querySelector('[data-blacklist-flash]');
  const reached = dialog.querySelector('[data-blacklist-reached]');
  const active = dialog.querySelector('[data-blacklist-active]');
  const retry = dialog.querySelector('[data-blacklist-retry]');
  const other = dialog.querySelector('[data-blacklist-other]');
  const otherSites = other.querySelector('div');
  const endpoint = '/internal/monloader/blacklist';
  let lookup;
  let lookupTimer;
  let loaded = false;
  let submitting = false;
  let names = new Map();

  function validTag() {
    return /^[^#~\-*\s\p{Cc}][^*\s\p{Cc}]*$/u.test(tag.value.trim());
  }

  function updateSubmit() {
    submit.disabled = submitting || !loaded || !validTag() || !form.querySelector('input[type="checkbox"]:checked');
  }

  function siteChoice(site, selected) {
    const row = document.createElement('label');
    row.className = 'blacklist-choice';
    const checkbox = document.createElement('input');
    checkbox.type = 'checkbox';
    checkbox.name = 'site';
    checkbox.value = site.id;
    checkbox.checked = selected.has(site.id);
    row.append(checkbox, ' ' + site.name);
    const meta = document.createElement('small');
    const details = [];
    if (site.present) details.push('already listed');
    if (site.rule_count) details.push(site.rule_count + (site.rule_count === 1 ? ' rule' : ' rules'));
    if (site.active_watches) details.push(site.active_watches + (site.active_watches === 1 ? ' watch' : ' watches'));
    if (site.last_reached) details.push('last OK ' + new Date(site.last_reached).toLocaleDateString());
    meta.textContent = details.join(' · ');
    row.append(meta);
    return row;
  }

  async function request(path, options) {
    const response = await fetch(path, options);
    if (response.redirected || response.status === 401) {
      showLoginNotice();
      throw new Error('Sign in to MonBooru to continue.');
    }
    if (!response.ok) {
      const message = response.headers.get('Content-Type')?.includes('text/plain') ? (await response.text()).trim() : '';
      throw new Error(message || 'The blacklist operation failed.');
    }
    return response.json();
  }

  function selectedSites() {
    return new Set(Array.from(form.querySelectorAll('input[name="site"]:checked'), input => input.value));
  }

  async function loadSites() {
    if (!validTag() || !dialog.open) return;
    const current = new AbortController();
    lookup = current;
    retry.hidden = true;
    setFlashText(flash, 'warn', 'Reading MonLoader blacklists…');
    try {
      const data = await request(endpoint + '?' + new URLSearchParams({tag: tag.value.trim()}), {signal: current.signal});
      if (lookup !== current || !dialog.open) return;
      const selected = selectedSites();
      names = new Map(data.sites.map(site => [site.id, site.name]));
      reached.replaceChildren();
      otherSites.replaceChildren();
      for (const site of data.sites) {
        const container = site.last_reached || site.active_watches ? reached : otherSites;
        container.append(siteChoice(site, selected));
      }
      active.hidden = !reached.childElementCount;
      other.hidden = !otherSites.childElementCount;
      dialog.querySelector('[data-blacklist-global-status]').textContent = data.global_present ? ' already listed' : '';
      loaded = true;
      flash.replaceChildren();
    } catch (error) {
      if (lookup !== current || current.signal.aborted) return;
      retry.hidden = false;
      setFlashText(flash, 'err', error.message);
    }
    updateSubmit();
  }

  function refreshSites() {
    lookup?.abort();
    clearTimeout(lookupTimer);
    loaded = false;
    retry.hidden = true;
    updateSubmit();
    if (validTag()) {
      lookupTimer = setTimeout(loadSites, 220);
    } else {
      setFlashText(flash, 'err', 'Enter one tag without spaces, wildcards or negation.');
    }
  }

  function open(value) {
    if (dialog.open) return;
    tag.value = value;
    global.checked = false;
    reached.replaceChildren();
    otherSites.replaceChildren();
    active.hidden = true;
    other.hidden = true;
    other.open = false;
    dialog.querySelector('[data-blacklist-global-status]').textContent = '';
    flash.replaceChildren();
    dialog.showModal();
    refreshSites();
  }

  document.addEventListener('click', function (event) {
    const trigger = event.target.closest('[data-blacklist-tag]');
    if (trigger) open(trigger.dataset.blacklistTag);
  });
  tag.addEventListener('input', refreshSites);
  retry.addEventListener('click', refreshSites);
  form.addEventListener('change', updateSubmit);
  dialog.addEventListener('close', function () {
    lookup?.abort();
    clearTimeout(lookupTimer);
  });

  form.addEventListener('submit', async function (event) {
    event.preventDefault();
    updateSubmit();
    if (submit.disabled) return;
    const payload = {tag: tag.value.trim(), global: global.checked, sites: [...selectedSites()]};
    submitting = true;
    form.inert = true;
    updateSubmit();
    const preventClose = event => event.preventDefault();
    dialog.addEventListener('cancel', preventClose);
    try {
      const data = await request(endpoint, {
        method: 'POST',
        body: JSON.stringify(payload),
        headers: {'Content-Type': 'application/json', 'X-CSRF-Token': getCSRFToken()}
      });
      const label = id => id === 'global' ? 'global blacklist' : (names.get(id) || id);
      const messages = [];
      if (data.added.length) messages.push('Tag added to MonLoader blacklist (' + data.added.map(label).join(', ') + ').');
      if (data.present.length) messages.push('Tag already blacklisted (' + data.present.map(label).join(', ') + ').');
      if (!messages.length) throw new Error('MonLoader did not confirm the operation.');
      dialog.close();
      showActionFlash(escapeHTML(messages.join(' ')), 'ok');
    } catch (error) {
      setFlashText(flash, 'err', error.message);
    } finally {
      dialog.removeEventListener('cancel', preventClose);
      form.inert = false;
      submitting = false;
      updateSubmit();
    }
  });
})();
