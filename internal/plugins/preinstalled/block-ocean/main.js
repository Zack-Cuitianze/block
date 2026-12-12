import { callHost, serve } from '/runtime/block-sdk.js';

const SALT = 'ocean-salt';
const copy = {
  zh: {
    title: '海洋', style: '主题样式', coast: '搭配海景',
    palette: '界面配色', salt: '海盐蓝',
    blocked: '请在「插件管理 → 主题」中开启海洋，选择「优先使用」。',
    apply: '应用海洋', failed: '无法应用海洋，请重试。',
  },
  en: {
    title: 'Ocean', style: 'Style', coast: 'With scenery',
    palette: 'Color palette', salt: 'Sea Salt Blue',
    blocked: 'In Plugin Controls > Themes, enable Ocean and select Prefer.',
    apply: 'Apply Ocean', failed: 'Could not apply Ocean. Please try again.',
  },
};
let t = copy.zh;

function setLocale(locale) {
  t = String(locale).toLowerCase().startsWith('en') ? copy.en : copy.zh;
}

function apply() {
  return callHost('host.ui.set_theme_skin', { id: SALT, enabled: true });
}

function settings(skin, status = '') {
  return {
    page: {
      title: t.title, status,
      cards: [{ id: 'ocean', items: [{ kind: 'kv', rows: [
        { label: t.style, value: t.coast },
        { label: t.palette, value: t.salt },
      ] }] }],
      header_actions: skin.enabled ? [] : [{ id: 'apply', label: t.apply, variant: 'primary' }],
    },
    values: {},
  };
}

serve((method, params = {}) => {
  switch (method) {
    case 'plugin.initialize': {
      setLocale(params.locale);
      const skin = callHost('host.ui.theme_skin_state', {});
      if (!skin.enabled || skin.id !== SALT) apply();
      return { ready: true };
    }
    case 'plugin.render':
      return settings(callHost('host.ui.theme_skin_state', {}));
    case 'plugin.action': {
      const skin = callHost('host.ui.theme_skin_state', {});
      if (params.action_id !== 'apply') return { ok: false, ...settings(skin) };
      try {
        const updated = apply();
        if (!updated.enabled) return { ok: false, ...settings(skin, t.blocked) };
        return { ok: true, ...settings(updated) };
      } catch {
        return { ok: false, status: t.failed, ...settings(skin, t.failed) };
      }
    }
    case 'plugin.event':
      if (params.event === 'locale.changed') setLocale(params.locale);
      return { handled: params.event === 'locale.changed' };
    case 'plugin.shutdown':
      return { ok: true };
    default:
      throw new Error(t.failed);
  }
});
