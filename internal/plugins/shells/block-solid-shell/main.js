import { serve, callHost } from '/runtime/block-sdk.js';

const STORAGE_KEY = 'config';
const SETTINGS_PAGE_SURFACE = 'settings_page';
const SUPPORTED_SURFACES = new Set([SETTINGS_PAGE_SURFACE]);

const PRESETS = ['classic-solid', 'classic-solid-contrast'];
const DEFAULT_CONFIG = { preset: 'classic-solid' };
const CHINESE_TEXT = /[\u3000-\u303f\u4e00-\u9fff\uff00-\uffef]/;

const TEXTS = {
  zh: {
    page_title: '素笺',
    card_title: '界面风格',
    reset_default: '恢复默认',
    reset_done: '已恢复柔和风格',
    skin_unsupported: '请更新 Block 后再切换主题',
    save_failed: '保存主题设置失败，请稍后重试',
    preset_label: '显示模式',
    presets: {
      'classic-solid': '柔和',
      'classic-solid-contrast': '透明模式',
    },
    unknown_action: '未知操作：{action}',
    unsupported_surface: '不支持的界面：{surface}',
    unsupported_method: '不支持的方法：{method}',
  },
  en: {
    page_title: 'Vellum',
    card_title: 'Appearance',
    reset_default: 'Restore Defaults',
    reset_done: 'Restored the Soft preset',
    skin_unsupported: 'Update Block to switch themes',
    save_failed: 'Failed to save theme settings. Please try again.',
    preset_label: 'Display mode',
    presets: {
      'classic-solid': 'Soft',
      'classic-solid-contrast': 'Transparent Mode',
    },
    unknown_action: 'Unknown action: {action}',
    unsupported_surface: 'Unsupported surface: {surface}',
    unsupported_method: 'Unsupported method: {method}',
  },
};

let locale = 'zh';

function isPlainObject(value) {
  return Boolean(value) && typeof value === 'object' && !Array.isArray(value);
}

function isEn() {
  return String(locale || '').trim().toLowerCase().startsWith('en');
}

function text() {
  return isEn() ? TEXTS.en : TEXTS.zh;
}

function localizeError(message) {
  const raw = String(message || '').trim();
  if (isEn() && CHINESE_TEXT.test(raw)) {
    return 'Operation failed';
  }
  return raw || (isEn() ? 'Operation failed' : '操作失败');
}

function normalize(cfg) {
  const out = { ...DEFAULT_CONFIG };
  if (!isPlainObject(cfg)) {
    return out;
  }
  const preset = String(cfg.preset ?? '').trim().toLowerCase();
  if (PRESETS.includes(preset)) {
    out.preset = preset;
  }
  return out;
}

function loadConfig() {
  // Appearance can choose a different preset for each color mode.
  try {
    const skin = callHost('host.ui.theme_skin_state', {});
    if (skin?.enabled && PRESETS.includes(skin.id)) return { preset: skin.id };
  } catch {
    // Older hosts only persist the plugin's own settings.
  }
  return storedConfig();
}

function storedConfig() {
  try {
    const res = callHost('host.storage.get', { key: STORAGE_KEY });
    if (isPlainObject(res) && res.found && isPlainObject(res.value)) {
      return normalize(res.value);
    }
  } catch {
    return { ...DEFAULT_CONFIG };
  }
  return { ...DEFAULT_CONFIG };
}

function saveConfig(cfg) {
  try {
    callHost('host.storage.set', { key: STORAGE_KEY, value: cfg });
    return { saved: true, unsupported: false };
  } catch (err) {
    if (err && err.code === -32601) {
      return { saved: false, unsupported: true };
    }
    throw err;
  }
}

function syncHostTheme(cfg) {
  try {
    callHost('host.ui.set_theme_skin', {
      id: cfg.preset,
      enabled: true,
    });
    return { applied: true, unsupported: false };
  } catch (err) {
    if (err && err.code === -32601) {
      return { applied: false, unsupported: true };
    }
    throw err;
  }
}

function applyPreset(nextCfg, prevCfg) {
  try {
    saveConfig(nextCfg);
  } catch {
    return { ok: false, reason: 'save_failed' };
  }
  try {
    const sync = syncHostTheme(nextCfg);
    if (sync.unsupported) {
      return { ok: false, reason: 'skin_unsupported' };
    }
    return { ok: true, reason: '' };
  } catch (err) {
    try {
      saveConfig(prevCfg);
    } catch {
      // Best-effort rollback when host theme application fails.
    }
    throw err;
  }
}

function validateSurface(params) {
  const surface = String((params && params.surface) || SETTINGS_PAGE_SURFACE).trim() || SETTINGS_PAGE_SURFACE;
  if (!SUPPORTED_SURFACES.has(surface)) {
    throw new Error(text().unsupported_surface.replace('{surface}', surface));
  }
  return surface;
}

function buildPage(cfg, status = '') {
  const t = text();
  return {
    title: t.page_title,
    status,
    header_actions: [
      { id: 'reset_default', label: t.reset_default, variant: 'secondary' },
    ],
    cards: [
      {
        id: 'shell-card',
        title: t.card_title,
        items: [
          {
            kind: 'segmented',
            id: 'preset',
            label: t.preset_label,
            value: cfg.preset,
            options: PRESETS.map((k) => ({ value: k, label: t.presets[k] })),
          },
        ],
      },
    ],
  };
}

function handle(method, params) {
  const safeParams = isPlainObject(params) ? params : {};

  if (method === 'plugin.initialize') {
    const rawLocale = String(safeParams.locale || '').trim().toLowerCase();
    locale = rawLocale.startsWith('en') ? 'en' : 'zh';
    const cfg = loadConfig();
    syncHostTheme(cfg);
    return { ready: true };
  }

  if (method === 'plugin.render') {
    validateSurface(safeParams);
    const prevCfg = loadConfig();
    let cfg = prevCfg;
    let status = '';
    const values = safeParams.values;
    if (isPlainObject(values) && typeof values.preset === 'string') {
      const nextPreset = values.preset.trim().toLowerCase();
      if (PRESETS.includes(nextPreset) && (nextPreset !== prevCfg.preset || nextPreset !== storedConfig().preset)) {
        const nextCfg = { preset: nextPreset };
        const res = applyPreset(nextCfg, prevCfg);
        if (res.ok) {
          cfg = nextCfg;
        } else if (res.reason === 'skin_unsupported') {
          cfg = nextCfg;
          status = text().skin_unsupported;
        } else {
          status = text().save_failed;
        }
      }
    }
    return { page: buildPage(cfg, status), values: cfg };
  }

  if (method === 'plugin.action') {
    validateSurface(safeParams);
    const t = text();
    const actionId = String(safeParams.action_id || '').trim();
    const prevCfg = loadConfig();
    if (actionId === 'reset_default') {
      const nextCfg = { ...DEFAULT_CONFIG };
      const res = applyPreset(nextCfg, prevCfg);
      if (!res.ok) {
        const status = res.reason === 'skin_unsupported' ? t.skin_unsupported : t.save_failed;
        const reportedCfg = res.reason === 'skin_unsupported' ? nextCfg : prevCfg;
        return {
          ok: false,
          tone: 'warning',
          status,
          values: reportedCfg,
          page: buildPage(reportedCfg, status),
        };
      }
      const status = t.reset_done;
      return {
        ok: true,
        tone: 'success',
        status,
        values: nextCfg,
        page: buildPage(nextCfg, status),
      };
    }

    const status = t.unknown_action.replace('{action}', actionId);
    return {
      ok: false,
      tone: 'warning',
      status,
      values: prevCfg,
      page: buildPage(prevCfg),
    };
  }

  if (method === 'plugin.event') {
    const eventName = String(safeParams.event || '');
    if (eventName === 'locale.changed' && safeParams.locale) {
      const rawLocale = String(safeParams.locale).trim().toLowerCase();
      locale = rawLocale.startsWith('en') ? 'en' : 'zh';
      return { handled: true };
    }
    return { handled: false };
  }

  if (method === 'plugin.shutdown') {
    return { ok: true };
  }

  throw new Error(text().unsupported_method.replace('{method}', String(method || '')));
}

serve((method, params) => {
  try {
    return handle(method, params);
  } catch (err) {
    const localized = new Error(localizeError(err && err.message ? err.message : err));
    if (err && typeof err.code === 'number') {
      localized.code = err.code;
    }
    throw localized;
  }
});
