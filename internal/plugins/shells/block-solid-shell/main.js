import { serve, callHost } from '/runtime/block-sdk.js';

const preset = 'classic-solid';
let english = false;

function settings() {
  const active = callHost('host.ui.theme_skin_state', {}).enabled;
  const title = english ? 'Vellum' : '素笺';
  return {
    page: {
      title,
      header_actions: active ? [] : [{ id: 'apply', label: english ? 'Apply Vellum' : '应用素笺', variant: 'primary' }],
      cards: [{ id: 'vellum', items: [{ kind: 'kv', rows: [
        { label: english ? 'Style' : '界面风格', value: english ? 'Soft' : '柔和' },
      ] }] }],
    },
    values: {},
  };
}

serve((method, params = {}) => {
  switch (method) {
    case 'plugin.initialize':
      english = /^en/i.test(params.locale);
      return { ready: true };
    case 'plugin.render':
      return settings();
    case 'plugin.action': {
      if (params.action_id !== 'apply') return { ok: false, ...settings() };
      const skin = callHost('host.ui.set_theme_skin', { id: preset, enabled: true });
      return { ok: skin.enabled, ...settings() };
    }
    case 'plugin.event':
      if (params.event === 'locale.changed') english = /^en/i.test(params.locale);
      return { handled: params.event === 'locale.changed' };
    case 'plugin.shutdown':
      return { ok: true };
    default:
      throw new Error(english ? 'Unsupported method' : '不支持的方法');
  }
});
