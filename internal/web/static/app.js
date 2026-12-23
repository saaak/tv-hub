(() => {
  'use strict';

  const state = {
    tab: 'devices',
    devices: [],
    selectedDeviceId: null,
    apps: [],
    monitored: [],
    settings: null,
    search: '',
    filter: 'user',
    pollUntil: 0,
  };

  const $ = (sel, root = document) => root.querySelector(sel);
  const $$ = (sel, root = document) => Array.from(root.querySelectorAll(sel));
  const BASE_PATH = location.pathname.endsWith('/') ? location.pathname : location.pathname.replace(/[^/]*$/, '');
  function withBase(path) {
    return BASE_PATH + String(path).replace(/^\/+/, '');
  }

  const ESC = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' };
  function esc(v) {
    return String(v == null ? '' : v).replace(/[&<>"']/g, (c) => ESC[c]);
  }

  function fmtTime(iso) {
    if (!iso) return '—';
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return iso;
    return d.toLocaleString('zh-CN', {
      year: 'numeric', month: '2-digit', day: '2-digit',
      hour: '2-digit', minute: '2-digit', hour12: false,
    });
  }

  let toastTimer = null;
  function toast(message, isError = false) {
    const el = $('#toast');
    el.textContent = message;
    el.className = 'toast' + (isError ? ' error' : '');
    el.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { el.hidden = true; }, isError ? 6000 : 2800);
  }

  async function api(method, path, body) {
    const opts = { method, headers: {}, credentials: 'same-origin' };
    if (body !== undefined) {
      opts.headers['Content-Type'] = 'application/json';
      opts.body = JSON.stringify(body);
    }
    const res = await fetch(withBase(path), opts);
    const text = await res.text();
    let data = null;
    if (text) {
      try { data = JSON.parse(text); } catch { data = { raw: text }; }
    }
    if (!res.ok) {
      throw new Error((data && (data.error || data.message)) || ('HTTP ' + res.status));
    }
    return data;
  }

  /* ---------------- app icons ---------------- */

  function enqueueIcons(root) {
    $$('img[data-icon-src]', root).forEach((img) => {
      if (img.dataset.started) return;
      img.dataset.started = '1';
      img.addEventListener('load', () => {
        if (img.parentElement) img.parentElement.classList.add('has-icon');
      }, { once: true });
      img.addEventListener('error', () => {
        img.remove();
      }, { once: true });
      img.src = img.dataset.iconSrc;
    });
  }

  function iconHtml(app) {
    const seg = app.package.split('.').filter(Boolean).pop() || '?';
    const initials = seg.slice(0, 2).toUpperCase();
    if (!app.icon_available) {
      return `<span class="app-icon" aria-hidden="true"><span class="app-icon-fallback">${esc(initials)}</span></span>`;
    }
    const v = app.version_code || app.version_name || '0';
    const src = withBase(`api/apps/${app.id}/icon?v=${encodeURIComponent(v)}`);
    return `<span class="app-icon" aria-hidden="true"><span class="app-icon-fallback">${esc(initials)}</span><img data-icon-src="${esc(src)}" alt=""></span>`;
  }

  let iconPollTimer = null;

  // Icons are prefetched by the server in the background. While that runs,
  // poll the cached state (never ADB) so icons appear without reopening tabs.
  function watchIcons() {
    clearTimeout(iconPollTimer);
    if (state.tab !== 'apps') return;
    const d = state.devices.find((x) => x.id === state.selectedDeviceId);
    if (!d || !d.connected) return;
    const missing = state.apps.some((a) => a.installed && !a.is_system && !a.icon_available);
    if (!missing && !d.icons_syncing) return;
    iconPollTimer = setTimeout(async () => {
      await loadApps(true);
      await loadDevices(true);
      const dd = state.devices.find((x) => x.id === state.selectedDeviceId);
      if (dd && dd.icons_syncing) watchIcons();
    }, 2000);
  }

  /* ---------------- modal ---------------- */

  function openModal(title, html) {
    $('#modal-title').textContent = title;
    $('#modal-body').innerHTML = html;
    $('#modal').hidden = false;
  }

  function closeModal() {
    $('#modal').hidden = true;
    $('#modal-body').innerHTML = '';
    if (state.apps.length) renderApps();
  }

  function confirmModal(title, text, okLabel, onOk) {
    openModal(title, `<p>${esc(text)}</p>
      <div class="modal-actions">
        <button type="button" class="btn" id="confirm-cancel">取消</button>
        <button type="button" class="btn danger" id="confirm-ok">${esc(okLabel)}</button>
      </div>`);
    $('#confirm-cancel').addEventListener('click', closeModal);
    $('#confirm-ok').addEventListener('click', async () => {
      const btn = $('#confirm-ok');
      btn.disabled = true;
      try {
        await onOk();
        closeModal();
      } catch (e) {
        toast(e.message, true);
        btn.disabled = false;
      }
    });
  }

  /* ---------------- tabs ---------------- */

  function switchTab(name) {
    state.tab = name;
    $$('.tab').forEach((b) => b.classList.toggle('active', b.dataset.tab === name));
    $$('.panel').forEach((p) => p.classList.toggle('active', p.id === 'tab-' + name));
    if (name === 'devices') loadDevices(true);
    if (name === 'apps') {
      Promise.all([loadDevices(true), loadApps(true)]).then(() => watchIcons());
    }
    if (name === 'updates') loadMonitored(true);
    if (name === 'install') loadDevices(true);
    if (name === 'settings') loadSettings(true);
  }

  /* ---------------- devices ---------------- */

  async function loadDevices(silent = false) {
    try {
      const devices = await api('GET', '/api/devices');
      state.devices = devices;
      if (!state.selectedDeviceId || !devices.some((d) => d.id === state.selectedDeviceId)) {
        state.selectedDeviceId = devices.length ? devices[0].id : null;
      }
      if (!state.selectedDeviceId) {
        state.apps = [];
        renderApps();
      }
      renderDevices();
      renderDeviceSelect();
      renderInstallDevices();
    } catch (e) {
      if (!silent) toast(e.message, true);
    }
  }

  function renderDeviceSelect() {
    const sel = $('#app-device-select');
    if (!state.devices.length) {
      sel.innerHTML = '<option value="">没有设备</option>';
      sel.disabled = true;
      return;
    }
    sel.disabled = false;
    sel.innerHTML = state.devices.map((d) =>
      `<option value="${d.id}" ${d.id === state.selectedDeviceId ? 'selected' : ''}>${esc(d.name)}${d.connected ? '' : '（离线）'}</option>`).join('');
  }

  function deviceCard(d) {
    const info = d.info;
    const model = [info && info.manufacturer, info && info.model].filter(Boolean).join(' ');
    return `<div class="card device-card">
      <div class="device-head">
        <div>
          <div class="device-name">${esc(d.name)}
            <span class="badge ${d.connected ? 'connected' : 'offline'}" title="ADB 仅在读取和安装时临时占用，空闲时已释放">${d.connected ? '空闲' : '离线'}</span>
          </div>
          <div class="mono muted device-address">${esc(d.address)}</div>
        </div>
        <div class="device-actions">
          <button class="btn small" data-device-action="refresh" data-id="${d.id}">刷新</button>
          <button class="btn small danger" data-device-action="delete" data-id="${d.id}">删除</button>
        </div>
      </div>
      ${info ? `<div class="device-meta">
        <div class="meta-item"><span class="k">设备</span><span class="v">${esc(model || '—')}${info.brand ? ' · ' + esc(info.brand) : ''}</span></div>
        <div class="meta-item"><span class="k">Android</span><span class="v">${esc(info.android_version || '—')}（SDK ${esc(info.sdk_version || '—')}）</span></div>
        <div class="meta-item"><span class="k">主 ABI</span><span class="v mono">${esc(info.primary_abi || '—')}</span></div>
        <div class="meta-item"><span class="k">ABI 列表</span><span class="v mono">${esc((info.abi_list || []).join(', ') || '—')}</span></div>
      </div>` : ''}
      ${d.last_error ? `<div class="error-box">${esc(d.last_error)}</div>` : ''}
      <div class="device-foot">
        <span>上次同步：${fmtTime(d.last_connected_at)}</span>
        <span>上次读取：${fmtTime(d.last_seen_at)}</span>
      </div>
    </div>`;
  }

  function renderDevices() {
    $('#onboarding').hidden = state.devices.length > 0;
    $('#device-empty').hidden = state.devices.length > 0;
    $('#device-list').innerHTML = state.devices.map(deviceCard).join('');
  }

  function openAddDevice() {
    openModal('添加设备', `<form id="device-form">
      <label>设备名称
        <input id="dev-name" placeholder="客厅电视 / 电视盒子" autocomplete="off">
      </label>
      <label>ADB 地址
        <input id="dev-address" placeholder="192.168.1.50:5555" required autocomplete="off">
      </label>
      <label>配对端口（Android 11+ 无线调试，可选）
        <input id="dev-pair-port" inputmode="numeric" placeholder="电视「使用配对码配对设备」界面显示的端口" autocomplete="off">
      </label>
      <label>配对码（可选）
        <input id="dev-pair-code" inputmode="numeric" placeholder="6 位配对码" autocomplete="off">
      </label>
      <div class="hint-box">
        <b>Android 11+：</b>电视「开发者选项 → 无线调试」→「使用配对码配对设备」会显示 IP、配对端口和 6 位配对码；
        「ADB 地址」填无线调试主页面上的 IP:端口（与配对端口不同）。<br>
        <b>老设备 / 盒子：</b>打开网络调试（或先在电视端执行 <code>adb tcpip 5555</code>），地址填 IP:5555。<br>
        连接时电视可能弹出「允许 USB 调试」，请点允许。
      </div>
      <div class="modal-actions">
        <button type="button" class="btn" id="modal-cancel">取消</button>
        <button type="submit" class="btn primary">连接并读取应用</button>
      </div>
    </form>`);
    $('#modal-cancel').addEventListener('click', closeModal);
    const form = $('#device-form');
    form.addEventListener('submit', async (ev) => {
      ev.preventDefault();
      const submit = form.querySelector('button[type="submit"]');
      submit.disabled = true;
      submit.textContent = '连接中…';
      try {
        const dev = await api('POST', '/api/devices', {
          name: $('#dev-name').value.trim(),
          address: $('#dev-address').value.trim(),
          pair_port: $('#dev-pair-port').value.trim(),
          pair_code: $('#dev-pair-code').value.trim(),
        });
        closeModal();
        await loadDevices(true);
        state.selectedDeviceId = dev.id;
        renderDeviceSelect();
        await loadApps(true);
        await loadMonitored(true);
        if (dev.connected) {
          toast('已连接并读取应用列表');
          switchTab('apps');
        } else {
          toast(dev.last_error || '已添加设备，但连接失败，请检查电视上的调试开关和授权弹窗', true);
          switchTab('devices');
        }
      } catch (e) {
        toast(e.message, true);
        submit.disabled = false;
        submit.textContent = '连接并读取应用';
      }
    });
  }

  function openScanLAN() {
    openModal('扫描局域网', `<form id="scan-form">
      <label>扫描网段（可选）
        <input id="scan-cidr" placeholder="留空自动扫描当前局域网，也可以填 192.168.1.0/24" autocomplete="off">
      </label>
      <div class="hint-box">
        会探测网段内主机的 <code>5555</code> 端口，并通过 adb mDNS 查找 Android 11+ 无线调试服务。
        扫描只做 TCP 连通性探测，不会自动连接设备；发现后点击「添加设备」再读取信息和授权。
      </div>
      <div class="inline-actions">
        <button type="submit" class="btn primary" id="scan-start">开始扫描</button>
        <span id="scan-status" class="hint"></span>
      </div>
      <div id="scan-results"></div>
    </form>`);
    const form = $('#scan-form');
    const results = $('#scan-results');
    let candidates = [];

    function renderScanResults(list, notes) {
      if (!list.length) {
        results.innerHTML = `<p class="empty">${esc((notes && notes[0]) || '没有发现开放 ADB 端口的设备')}</p>`;
        return;
      }
      results.innerHTML = list.map((c) => {
        const source = c.source === 'mdns' ? '无线调试 mDNS' : `ADB 端口 ${c.port}`;
        const existing = c.existing
          ? `<span class="badge connected">已添加${c.existing_device_name ? '：' + esc(c.existing_device_name) : ''}</span>`
          : '';
        return `<div class="scan-item">
          <div>
            <div class="mono">${esc(c.address)}</div>
            <div class="muted">${esc(source)} ${existing}</div>
          </div>
          <button class="btn small ${c.existing ? '' : 'primary'}" data-scan-add="${esc(c.address)}" ${c.existing ? 'disabled' : ''}>${c.existing ? '已添加' : '添加设备'}</button>
        </div>`;
      }).join('');
    }

    form.addEventListener('submit', async (ev) => {
      ev.preventDefault();
      const btn = $('#scan-start');
      const status = $('#scan-status');
      btn.disabled = true;
      btn.textContent = '扫描中…';
      status.textContent = '';
      results.innerHTML = '';
      try {
        const res = await api('POST', '/api/scan-lan', { cidr: $('#scan-cidr').value.trim() });
        candidates = res.candidates || [];
        const cidrs = (res.cidrs && res.cidrs.length) ? `（${res.cidrs.join('、')}）` : '';
        status.textContent = `已扫描 ${res.scanned || 0} 个地址${cidrs}，发现 ${candidates.length} 个候选设备`;
        renderScanResults(candidates, res.notes || []);
      } catch (e) {
        status.textContent = e.message;
        toast(e.message, true);
      } finally {
        btn.disabled = false;
        btn.textContent = '开始扫描';
      }
    });

    results.addEventListener('click', async (ev) => {
      const btn = ev.target.closest('button[data-scan-add]');
      if (!btn || btn.disabled) return;
      const address = btn.dataset.scanAdd;
      btn.disabled = true;
      btn.textContent = '连接中…';
      try {
        const dev = await api('POST', '/api/devices', {
          name: address.split(':')[0],
          address,
        });
        closeModal();
        await loadDevices(true);
        state.selectedDeviceId = dev.id;
        renderDeviceSelect();
        await loadApps(true);
        await loadMonitored(true);
        if (dev.connected) {
          toast('已连接并读取应用列表');
          switchTab('apps');
        } else {
          toast(dev.last_error || '已添加设备，但连接失败，请检查电视上的调试开关和授权弹窗', true);
          switchTab('devices');
        }
      } catch (e) {
        toast(e.message, true);
        btn.disabled = false;
        btn.textContent = '添加设备';
      }
    });
  }

  async function onDeviceAction(ev) {
    const btn = ev.target.closest('button[data-device-action]');
    if (!btn) return;
    const id = Number(btn.dataset.id);
    const action = btn.dataset.deviceAction;
    if (action === 'delete') {
      const d = state.devices.find((x) => x.id === id);
      confirmModal('删除设备', `确定删除「${d ? d.name : '设备'}」？该设备上应用监控配置也会一并删除。`, '删除', async () => {
        await api('DELETE', `/api/devices/${id}`);
        toast('已删除设备');
        await loadDevices(true);
        await loadApps(true);
        await loadMonitored(true);
      });
      return;
    }
    const oldText = btn.textContent;
    btn.disabled = true;
    btn.textContent = '处理中…';
    try {
      if (action === 'refresh') {
        await api('POST', `/api/devices/${id}/refresh`);
        toast('设备信息与应用列表已刷新');
      } else if (action === 'disconnect') {
        await api('POST', `/api/devices/${id}/disconnect`);
        toast('已断开 ADB 连接');
      }
    } catch (e) {
      toast(e.message, true);
    } finally {
      btn.disabled = false;
      btn.textContent = oldText;
      await loadDevices(true);
      await loadApps(true);
      await loadMonitored(true);
    }
  }

  /* ---------------- apps ---------------- */

  async function loadApps(silent = false) {
    if (!state.selectedDeviceId) {
      state.apps = [];
      renderApps();
      return;
    }
    try {
      state.apps = await api('GET', `/api/devices/${state.selectedDeviceId}/apps`);
      renderApps();
    } catch (e) {
      if (!silent) toast(e.message, true);
    }
  }

  const STATUS_META = {
    unknown: { label: '未检查', cls: 'status-unknown' },
    up_to_date: { label: '已是最新', cls: 'status-ok' },
    update_available: { label: '有更新', cls: 'status-update' },
    error: { label: '检查失败', cls: 'status-error' },
  };

  function statusBadge(status) {
    const m = STATUS_META[status] || STATUS_META.unknown;
    return `<span class="badge ${m.cls}">${m.label}</span>`;
  }

  function visibleApps() {
    const q = state.search.trim().toLowerCase();
    let list = state.apps.slice();
    if (state.filter === 'user') list = list.filter((a) => a.installed && !a.is_system);
    if (state.filter === 'system') list = list.filter((a) => a.installed && a.is_system);
    if (state.filter === 'monitored') list = list.filter((a) => a.monitor_enabled);
    if (q) {
      list = list.filter((a) =>
        a.package.toLowerCase().includes(q) ||
        (a.version_name || '').toLowerCase().includes(q) ||
        (a.repo || '').toLowerCase().includes(q));
    }
    list.sort((a, b) => (Number(b.monitor_enabled) - Number(a.monitor_enabled)) || a.package.localeCompare(b.package));
    return list;
  }

  function appRow(a) {
    const version = [a.version_name, a.version_code ? `(${a.version_code})` : ''].filter(Boolean).join(' ');
    return `<div class="app-row ${a.monitor_enabled ? 'monitored' : ''}">
      <label class="check" title="勾选后监控该应用">
        <input type="checkbox" data-monitor="${a.id}" ${a.monitor_enabled ? 'checked' : ''}>
      </label>
      ${iconHtml(a)}
      <div class="app-main">
        <div class="app-title">
          <span class="pkg mono">${esc(a.package)}</span>
          ${a.is_system ? '<span class="badge system">系统</span>' : ''}
          ${!a.installed ? '<span class="badge offline">已卸载</span>' : ''}
          ${a.monitor_enabled ? statusBadge(a.check_status) : ''}
        </div>
        <div class="app-version">版本 ${esc(version || '—')}${a.latest_tag ? ` · 最新 ${esc(a.latest_tag)}` : ''}</div>
        ${a.monitor_enabled ? `<div class="app-monitor">
          <span>仓库 <span class="mono">${esc(a.repo)}</span></span>
          ${a.auto_install ? '<span class="badge">自动安装</span>' : ''}
          ${a.use_ai ? '<span class="badge">AI 选包</span>' : ''}
          <span class="muted">上次检查 ${fmtTime(a.last_checked_at)}</span>
        </div>` : ''}
        ${a.install_message ? `<div class="install-msg ${a.install_state === 'failed' ? 'failed' : a.install_state === 'done' ? 'done' : ''}">${esc(a.install_message)}</div>` : ''}
        ${a.last_error ? `<div class="error-text">${esc(a.last_error)}</div>` : ''}
      </div>
      <div class="app-actions">
        ${a.busy ? `<span class="badge installing">${esc(a.busy)}</span>` : ''}
        ${a.monitor_enabled ? `<button class="btn small" data-app-check="${a.id}" ${a.busy ? 'disabled' : ''}>检查</button>` : ''}
        <button class="btn small" data-app-config="${a.id}">配置</button>
      </div>
    </div>`;
  }

  function renderApps() {
    const empty = $('#apps-empty');
    if (!state.devices.length) {
      $('#app-list').innerHTML = '';
      empty.hidden = false;
      empty.textContent = '请先在「设备」页添加电视或盒子';
      $('#apps-hint').textContent = '';
      return;
    }
    const list = visibleApps();
    const monitoredCount = state.apps.filter((a) => a.monitor_enabled).length;
    const userCount = state.apps.filter((a) => a.installed && !a.is_system).length;
    const systemCount = state.apps.filter((a) => a.installed && a.is_system).length;
    $('#apps-hint').textContent = `第三方 ${userCount} / 系统 ${systemCount}，已监控 ${monitoredCount} 个`;
    empty.hidden = list.length > 0;
    if (!list.length) {
      empty.textContent = state.apps.length ? '没有匹配的应用' : '还没有应用列表，点击「刷新列表」从设备读取';
    }
    $('#app-list').innerHTML = list.map(appRow).join('');
    enqueueIcons($('#app-list'));
  }

  function openAppConfig(id) {
    const app = state.apps.find((a) => a.id === id) || state.monitored.find((a) => a.id === id);
    if (!app) return;
    const dev = state.devices.find((d) => d.id === app.device_id);
    const abis = dev && dev.info ? (dev.info.abi_list || []).join(', ') : '';
    const aiEnabled = !!(state.settings && state.settings.ai && state.settings.ai.enabled);
    const version = [app.version_name, app.version_code ? `(${app.version_code})` : ''].filter(Boolean).join(' ') || '—';
    openModal('监控配置 · ' + app.package, `<form id="app-form">
      <div class="hint-box">
        <span class="mono">${esc(app.package)}</span> · 当前版本 ${esc(version)}<br>
        设备 ABI：<span class="mono">${esc(abis || '未知（请先刷新设备）')}</span>
      </div>
      <label>GitHub 仓库（owner/repo）
        <input id="cfg-repo" placeholder="例如 2dust/v2rayNG" value="${esc(app.repo || '')}" required autocomplete="off">
      </label>
      <label class="check">
        <input type="checkbox" id="cfg-ai" ${app.use_ai ? 'checked' : ''}>
        AI 选择安装包${aiEnabled ? '' : '（全局 AI 未启用）'}
      </label>
      <label class="check">
        <input type="checkbox" id="cfg-auto" ${app.auto_install ? 'checked' : ''}>
        发现更新后自动安装
      </label>
      <label>资产关键词过滤（可选）
        <input id="cfg-filter" placeholder="例如 arm64 或 TV" value="${esc(app.asset_filter || '')}" autocomplete="off">
      </label>
      <p class="hint">默认按设备 ABI 关键字从 Release 的 APK 中选择；勾选后先让 AI 从候选 APK 里选安装包，失败时回退到规则。</p>
      <div class="modal-actions">
        <button type="button" class="btn" id="modal-cancel">取消</button>
        <button type="submit" class="btn primary">保存并启用监控</button>
      </div>
    </form>`);
    $('#modal-cancel').addEventListener('click', closeModal);
    const form = $('#app-form');
    form.addEventListener('submit', async (ev) => {
      ev.preventDefault();
      const submit = form.querySelector('button[type="submit"]');
      submit.disabled = true;
      submit.textContent = '保存中…';
      try {
        await api('PUT', `/api/apps/${id}`, {
          monitor_enabled: true,
          repo: $('#cfg-repo').value.trim(),
          use_ai: $('#cfg-ai').checked,
          auto_install: $('#cfg-auto').checked,
          asset_filter: $('#cfg-filter').value.trim(),
        });
      } catch (e) {
        toast(e.message, true);
        submit.disabled = false;
        submit.textContent = '保存并启用监控';
        return;
      }
      closeModal();
      toast('已保存，正在检查更新…');
      state.pollUntil = Date.now() + 60000;
      try {
        const checked = await api('POST', `/api/apps/${id}/check`);
        toast(resultSummary(checked));
      } catch (e) {
        toast(e.message, true);
      }
      await Promise.all([loadApps(true), loadMonitored(true)]);
    });
  }

  function resultSummary(app) {
    if (!app) return '检查完成';
    if (app.check_status === 'up_to_date') return `已是最新：${app.latest_tag || ''}`.trim();
    if (app.check_status === 'update_available') return `发现新版本 ${app.latest_tag || ''}`.trim();
    if (app.check_status === 'error') return app.last_error || '检查失败';
    return '检查完成';
  }

  async function toggleMonitor(id, checked) {
    if (checked) {
      const app = state.apps.find((a) => a.id === id);
      if (!app || !app.repo) {
        openAppConfig(id);
        return;
      }
    }
    try {
      await api('PUT', `/api/apps/${id}`, { monitor_enabled: checked });
      toast(checked ? '已开始监控' : '已停止监控');
    } catch (e) {
      toast(e.message, true);
    }
    state.pollUntil = Date.now() + 30000;
    await Promise.all([loadApps(true), loadMonitored(true)]);
  }

  async function checkOne(id, btn) {
    if (btn) {
      btn.disabled = true;
      btn.textContent = '检查中…';
    }
    try {
      const res = await api('POST', `/api/apps/${id}/check`);
      toast(resultSummary(res));
    } catch (e) {
      toast(e.message, true);
    }
    state.pollUntil = Date.now() + 30000;
    await Promise.all([loadApps(true), loadMonitored(true)]);
  }

  async function refreshDeviceApps() {
    if (!state.selectedDeviceId) {
      toast('请先在「设备」页添加设备', true);
      return;
    }
    const btn = $('#refresh-apps');
    btn.disabled = true;
    btn.textContent = '刷新中…';
    try {
      await api('POST', `/api/devices/${state.selectedDeviceId}/refresh`);
      toast('应用列表已刷新');
    } catch (e) {
      toast(e.message, true);
    } finally {
      btn.disabled = false;
      btn.textContent = '刷新列表';
      await loadDevices(true);
      await loadApps(true);
      watchIcons();
    }
  }

  function onAppChange(ev) {
    const cb = ev.target.closest('input[data-monitor]');
    if (!cb) return;
    toggleMonitor(Number(cb.dataset.monitor), cb.checked);
  }

  function onAppClick(ev) {
    const checkBtn = ev.target.closest('button[data-app-check]');
    if (checkBtn) {
      checkOne(Number(checkBtn.dataset.appCheck), checkBtn);
      return;
    }
    const cfgBtn = ev.target.closest('button[data-app-config]');
    if (cfgBtn) openAppConfig(Number(cfgBtn.dataset.appConfig));
  }

  /* ---------------- updates ---------------- */

  async function loadMonitored(silent = false) {
    try {
      state.monitored = await api('GET', '/api/monitored');
      renderUpdates();
    } catch (e) {
      if (!silent) toast(e.message, true);
    }
  }

  function updateCard(a) {
    const canInstall = !!a.latest_asset_url && a.check_status === 'update_available' && !a.busy;
    const installLabel = a.install_state === 'downloading' ? '下载中…'
      : a.install_state === 'installing' ? '安装中…' : '安装更新';
    return `<div class="card update-card">
      <div class="update-head">
        <div class="update-head-main">
          ${iconHtml(a)}
          <div>
            <div class="app-title">
              <span class="pkg mono">${esc(a.package)}</span>
              <span class="badge device">${esc(a.device_name || '设备')}</span>
              ${!a.installed ? '<span class="badge offline">已卸载</span>' : ''}
              ${a.auto_install ? '<span class="badge">自动安装</span>' : ''}
              ${a.use_ai ? '<span class="badge">AI 选包</span>' : ''}
            </div>
            <div class="muted">
              仓库 <a href="https://github.com/${esc(a.repo)}" target="_blank" rel="noopener noreferrer">${esc(a.repo)}</a>
              · 当前版本 ${esc(a.version_name || '—')}${a.version_code ? ` (${esc(a.version_code)})` : ''}
            </div>
          </div>
        </div>
        <div>${statusBadge(a.check_status)}</div>
      </div>
      <div class="update-grid">
        <div class="kv"><span class="k">最新 Release</span><span class="v mono">${esc(a.latest_tag || '—')}</span></div>
        <div class="kv"><span class="k">发布时间</span><span class="v">${a.latest_release_at ? fmtTime(a.latest_release_at) : '—'}</span></div>
        <div class="kv"><span class="k">选择资产</span><span class="v mono">${esc(a.latest_asset || '—')}</span></div>
        <div class="kv"><span class="k">上次检查</span><span class="v">${fmtTime(a.last_checked_at)}</span></div>
      </div>
      ${a.selection_reason ? `<div class="reason">${esc(a.selection_reason)}</div>` : ''}
      ${a.busy ? `<div class="job-strip">进行中：${esc(a.busy)}</div>` : ''}
      ${a.install_message ? `<div class="install-msg ${a.install_state === 'failed' ? 'failed' : a.install_state === 'done' ? 'done' : ''}">${esc(a.install_message)}${a.last_install_at ? ' · ' + fmtTime(a.last_install_at) : ''}</div>` : ''}
      ${a.last_error ? `<div class="error-box">${esc(a.last_error)}</div>` : ''}
      <div class="update-actions">
        <button class="btn small" data-update-check="${a.id}" ${a.busy ? 'disabled' : ''}>检查更新</button>
        <button class="btn small primary" data-update-install="${a.id}" ${canInstall ? '' : 'disabled'}>${esc(installLabel)}</button>
      </div>
    </div>`;
  }

  function renderUpdates() {
    const list = state.monitored.slice();
    const updates = list.filter((a) => a.check_status === 'update_available').length;
    const badge = $('#update-badge');
    badge.hidden = updates === 0;
    badge.textContent = String(updates);
    $('#updates-empty').hidden = list.length > 0;
    $('#updates-hint').textContent = list.length
      ? `已监控 ${list.length} 个应用，${updates} 个有更新`
      : '定时检查已监控的应用，发现新版本后在这里安装';
    list.sort((a, b) => {
      const rank = (x) => x.check_status === 'update_available' ? 0 : x.check_status === 'error' ? 1 : 2;
      return rank(a) - rank(b) || a.package.localeCompare(b.package);
    });
    $('#updates-list').innerHTML = list.map(updateCard).join('');
    enqueueIcons($('#updates-list'));
  }

  async function checkAll() {
    const btn = $('#check-all');
    btn.disabled = true;
    btn.textContent = '检查中…';
    try {
      const res = await api('POST', '/api/check-all');
      toast(`已开始检查 ${res.started} 个应用`);
      state.pollUntil = Date.now() + 120000;
    } catch (e) {
      toast(e.message, true);
    } finally {
      btn.disabled = false;
      btn.textContent = '检查全部更新';
      await loadMonitored(true);
    }
  }

  async function onUpdateClick(ev) {
    const checkBtn = ev.target.closest('button[data-update-check]');
    if (checkBtn) {
      await checkOne(Number(checkBtn.dataset.updateCheck), checkBtn);
      return;
    }
    const installBtn = ev.target.closest('button[data-update-install]');
    if (!installBtn || installBtn.disabled) return;
    const id = Number(installBtn.dataset.updateInstall);
    installBtn.disabled = true;
    installBtn.textContent = '启动中…';
    try {
      await api('POST', `/api/apps/${id}/install`);
      toast('已开始下载并安装，状态会自动刷新');
      state.pollUntil = Date.now() + 600000;
    } catch (e) {
      toast(e.message, true);
    }
    await loadMonitored(true);
  }

  /* ---------------- manual install ---------------- */

  function fillInstallDeviceSelect(sel) {
    if (!sel) return;
    if (!state.devices.length) {
      sel.innerHTML = '<option value="">没有设备</option>';
      sel.disabled = true;
      return;
    }
    const prev = sel.value;
    sel.disabled = false;
    sel.innerHTML = state.devices.map((d) => {
      const selected = prev ? String(d.id) === prev : d.id === state.selectedDeviceId;
      return `<option value="${d.id}" ${selected ? 'selected' : ''}>${esc(d.name)}${d.connected ? '' : '（离线）'}</option>`;
    }).join('');
    if (prev && !state.devices.some((d) => String(d.id) === prev)) {
      sel.value = String(state.selectedDeviceId || state.devices[0].id);
    }
  }

  function renderInstallDevices() {
    fillInstallDeviceSelect($('#install-device-manual'));
    fillInstallDeviceSelect($('#install-device-github'));
  }

  function fmtBytes(n) {
    if (n == null || Number.isNaN(Number(n))) return '—';
    const v = Number(n);
    if (v < 1024) return `${v} B`;
    if (v < 1024 * 1024) return `${(v / 1024).toFixed(1)} KB`;
    return `${(v / 1024 / 1024).toFixed(1)} MB`;
  }

  function renderInstallResult(data) {
    const box = $('#install-result');
    if (!data) {
      box.hidden = true;
      box.innerHTML = '';
      return;
    }
    const rows = [];
    rows.push(`<div class="kv"><span class="k">设备</span><span class="v">${esc(data.device_name || '—')}</span></div>`);
    if (data.repo) rows.push(`<div class="kv"><span class="k">仓库</span><span class="v mono">${esc(data.repo)}</span></div>`);
    if (data.tag) rows.push(`<div class="kv"><span class="k">版本</span><span class="v mono">${esc(data.tag)}</span></div>`);
    if (data.asset) rows.push(`<div class="kv"><span class="k">安装包</span><span class="v mono">${esc(data.asset)}</span></div>`);
    if (data.package) rows.push(`<div class="kv"><span class="k">包名</span><span class="v mono">${esc(data.package)}</span></div>`);
    if (data.monitor_added) rows.push(`<div class="kv"><span class="k">自动更新</span><span class="v">已加入</span></div>`);
    if (data.bytes) rows.push(`<div class="kv"><span class="k">大小</span><span class="v">${esc(fmtBytes(data.bytes))}</span></div>`);
    box.hidden = false;
    box.innerHTML = `<h3>${esc(data.message || '安装完成')}</h3>
      <div class="update-grid">${rows.join('')}</div>
      ${data.monitor_error ? `<div class="error-text">加入自动更新失败：${esc(data.monitor_error)}</div>` : ''}
      ${data.reason ? `<div class="reason">${esc(data.reason)}</div>` : ''}`;
  }

  async function refreshAfterInstall() {
    state.pollUntil = Date.now() + 30000;
    await loadDevices(true);
    await Promise.all([loadApps(true), loadMonitored(true)]);
    renderInstallDevices();
  }

  async function uploadInstall() {
    const sel = $('#install-device-manual');
    const input = $('#install-file');
    const file = input.files && input.files[0];
    const out = $('#upload-result');
    if (!sel.value) {
      toast('请先选择目标设备', true);
      return;
    }
    if (!file) {
      toast('请选择 APK 文件', true);
      return;
    }
    if (!file.name.toLowerCase().endsWith('.apk')) {
      toast('只能上传 .apk 文件', true);
      return;
    }
    const btn = $('#upload-install');
    btn.disabled = true;
    btn.textContent = '上传并安装中…';
    out.textContent = '';
    try {
      const fd = new FormData();
      fd.append('apk', file, file.name);
      const res = await fetch(withBase(`api/devices/${sel.value}/install-upload`), {
        method: 'POST', body: fd, credentials: 'same-origin',
      });
      const text = await res.text();
      let data = null;
      if (text) {
        try { data = JSON.parse(text); } catch { data = { raw: text }; }
      }
      if (!res.ok) throw new Error((data && (data.error || data.message)) || ('HTTP ' + res.status));
      out.textContent = data.message || '安装完成';
      renderInstallResult(data);
      input.value = '';
      toast(data.message || '安装完成');
      await refreshAfterInstall();
    } catch (e) {
      out.textContent = e.message;
      toast(e.message, true);
    } finally {
      btn.disabled = false;
      btn.textContent = '上传并安装';
    }
  }

  async function githubInstall() {
    const sel = $('#install-device-github');
    const url = $('#install-github-url').value.trim();
    const out = $('#github-result');
    if (!sel.value) {
      toast('请先选择目标设备', true);
      return;
    }
    if (!url) {
      toast('请填写 GitHub 仓库或 Release 链接', true);
      return;
    }
    const btn = $('#github-install');
    btn.disabled = true;
    btn.textContent = '解析并安装中…';
    out.textContent = '';
    try {
      const data = await api('POST', `/api/devices/${sel.value}/install-github`, {
        link: url,
        asset_filter: $('#install-github-filter').value.trim(),
        use_ai: $('#install-github-ai').checked,
        auto_update: $('#install-github-auto').checked,
      });
      out.textContent = data.message || '安装完成';
      renderInstallResult(data);
      toast(data.message || '安装完成');
      await refreshAfterInstall();
    } catch (e) {
      out.textContent = e.message;
      toast(e.message, true);
    } finally {
      btn.disabled = false;
      btn.textContent = '下载并安装';
    }
  }

  /* ---------------- settings ---------------- */

  async function loadSettings(silent = false) {
    try {
      const s = await api('GET', '/api/settings');
      state.settings = s;
      $('#set-proxy').value = s.proxy_url || '';
      $('#set-ai-enabled').checked = !!(s.ai && s.ai.enabled);
      $('#set-ai-base').value = (s.ai && s.ai.base_url) || '';
      $('#set-ai-key').value = (s.ai && s.ai.api_key) || '';
      $('#set-ai-model').value = (s.ai && s.ai.model) || '';
      $('#set-poll').value = s.poll_interval_sec || 300;
      $('#settings-version').textContent = '服务版本：' + (s.version || 'dev');
      $('#version').textContent = s.version ? 'v' + s.version : '';
    } catch (e) {
      if (!silent) toast(e.message, true);
    }
  }

  function aiFormValue() {
    return {
      enabled: $('#set-ai-enabled').checked,
      base_url: $('#set-ai-base').value.trim(),
      api_key: $('#set-ai-key').value.trim(),
      model: $('#set-ai-model').value.trim(),
      timeout_sec: (state.settings && state.settings.ai && state.settings.ai.timeout_sec) || 30,
    };
  }

  async function saveSettings() {
    const btn = $('#save-settings');
    btn.disabled = true;
    btn.textContent = '保存中…';
    try {
      const s = await api('PUT', '/api/settings', {
        proxy_url: $('#set-proxy').value.trim(),
        ai: aiFormValue(),
        poll_interval_sec: Number($('#set-poll').value) || 300,
      });
      state.settings = s;
      toast('设置已保存');
      await loadSettings(true);
    } catch (e) {
      toast(e.message, true);
    } finally {
      btn.disabled = false;
      btn.textContent = '保存设置';
    }
  }

  async function testAI() {
    const btn = $('#test-ai');
    const out = $('#test-ai-result');
    const cfg = aiFormValue();
    cfg.enabled = true;
    btn.disabled = true;
    btn.textContent = '测试中…';
    out.textContent = '';
    try {
      await api('POST', '/api/settings/test-ai', { ai: cfg });
      out.textContent = '连接成功';
      toast('AI 连接成功');
    } catch (e) {
      out.textContent = e.message;
      toast(e.message, true);
    } finally {
      btn.disabled = false;
      btn.textContent = '测试 AI 连接';
    }
  }

  /* ---------------- polling & boot ---------------- */

  async function pollTick() {
    if (document.hidden) return;
    try {
      const active = Date.now() < state.pollUntil;
      if (state.tab === 'updates' || active) await loadMonitored(true);
      if (state.tab === 'apps' && active) await loadApps(true);
      if (state.tab === 'devices' && active) await loadDevices(true);
    } catch (e) { /* ignore polling errors */ }
  }

  function setupEvents() {
    $$('.tab').forEach((b) => b.addEventListener('click', () => switchTab(b.dataset.tab)));
    $('#add-device').addEventListener('click', openAddDevice);
    $('#scan-lan').addEventListener('click', openScanLAN);
    $('#device-list').addEventListener('click', onDeviceAction);
    $('#app-device-select').addEventListener('change', (ev) => {
      state.selectedDeviceId = Number(ev.target.value) || null;
      loadApps();
    });
    $('#app-search').addEventListener('input', (ev) => {
      state.search = ev.target.value;
      renderApps();
    });
    $('#app-filter').addEventListener('change', (ev) => {
      state.filter = ev.target.value;
      renderApps();
    });
    $('#refresh-apps').addEventListener('click', refreshDeviceApps);
    $('#app-list').addEventListener('change', onAppChange);
    $('#app-list').addEventListener('click', onAppClick);
    $('#check-all').addEventListener('click', checkAll);
    $('#updates-list').addEventListener('click', onUpdateClick);
    $('#upload-install').addEventListener('click', uploadInstall);
    $('#github-install').addEventListener('click', githubInstall);
    $('#install-file').addEventListener('change', (ev) => {
      const f = ev.target.files && ev.target.files[0];
      $('#upload-result').textContent = f ? `${f.name} · ${fmtBytes(f.size)}` : '';
    });
    $('#save-settings').addEventListener('click', saveSettings);
    $('#test-ai').addEventListener('click', testAI);
    $('#modal-close').addEventListener('click', closeModal);
    $('#modal').addEventListener('click', (ev) => {
      if (ev.target.id === 'modal') closeModal();
    });
    document.addEventListener('keydown', (ev) => {
      if (ev.key === 'Escape' && !$('#modal').hidden) closeModal();
    });
  }

  async function init() {
    setupEvents();
    await loadSettings();
    await loadDevices();
    if (state.selectedDeviceId) await loadApps(true);
    await loadMonitored(true);
    setInterval(pollTick, 4000);
  }

  init();
})();
