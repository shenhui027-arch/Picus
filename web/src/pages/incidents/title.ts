import type { TFunction } from 'i18next';
import type { IncidentTitle } from './api';

/** Renders system titles in the current language, with the recorded title as a fallback. */
export function incidentTitle(incident: IncidentTitle, t: TFunction): string {
  const labels = incident.labels ?? {};
  let message = incident.title_key;
  let params = incident.title_params ?? {};
  if (!message && labels.source === 'inspection' && labels.inspection_device && labels.inspection_check) {
    message = 'inspection.title';
    params = { device: labels.inspection_device, check: labels.inspection_check, status: labels.inspection_status ?? '' };
  }
  if (!message) return incident.title;
  if (message === 'inspection.title' && params.check) {
    const status = params.status ?? '';
    params = {
      ...params,
      check: t(`inspection.checks.${params.check}`, { ns: 'incidents', defaultValue: params.check }),
      status: t(`inspection.status.${status}`, { ns: 'incidents', defaultValue: status }),
    };
  } else if (message === 'hostSecurity.title' && params.check) {
    params = { ...params, check: t(`hostCheckTitles.${params.check}`, { ns: 'incidents', defaultValue: params.check }) };
  }
  return t(message, { ns: 'incidents', replace: params, defaultValue: incident.title });
}
