// ?demo=nofss: the setup screen without a usable fss (marker: FSS_NOFSS_DEMO_MARKER_3d90).
// os=linux|darwin|windows  gone=1 (a chosen copy that was moved)
import type { Status } from '../../lib/api';

export const DEMO_MARKER = 'FSS_NOFSS_DEMO_MARKER_3d90';

const p = new URLSearchParams(location.search);

export const status: Status = {
  state: 'fss_not_found', os: p.get('os') ?? 'linux', found: false, fssPath: '', source: '',
  configuredPath: p.get('gone') === '1' ? '/home/ana/Downloads/fss' : '', fss: null, formatSupported: false,
  minFormatVersion: 1, maxFormatVersion: 1, minFssVersion: '1.37.0',
  error: { kind: 'not_found', code: '', message: 'fss was not found.', detail: '' }, needsNewerFss: false,
  capabilities: { configEdit: false, targetsFrom: false, progress: false, stdinCancel: false, forget: false }
};
