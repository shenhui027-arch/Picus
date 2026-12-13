import { ChevronLeft } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link, useLocation } from 'react-router';
import { serviceContext } from '../telemetry/serviceContext';

const detail = /^\/(services|devices\/hosts|devices\/middleware)\/([1-9]\d*)$/;

// Carry an internal route in history state. Never copy a snapshot token or a raw return URL.
export function assetReturnState(pathname: string, search: string) {
  const match = detail.exec(pathname);
  if (pathname !== '/services' && (!match || !Number.isSafeInteger(Number(match[2])))) return undefined;
  const params = new URLSearchParams(search);
  const context = serviceContext(params);
  const tab = params.get('tab');
  if (tab && match) context.set('tab', tab);
  return { assetFrom: pathname + (context.size ? `?${context}` : '') };
}

export function useAssetJump() {
  const { pathname, search } = useLocation();
  return assetReturnState(pathname, search);
}

export function useAssetReturn() {
  const { state } = useLocation();
  const { t } = useTranslation('common');
  const raw = state?.assetFrom;
  if (typeof raw !== 'string') return null;
  const [path, search] = raw.split('?');
  const target = assetReturnState(path, search ?? '');
  if (!target) return null;
  const key = path === '/services' ? 'list' : path.startsWith('/services/') ? 'service' : path.startsWith('/devices/hosts/') ? 'host' : 'middleware';
  const returnState = key === 'list' && Number.isSafeInteger(state.assetRowId)
    ? { from: target.assetFrom, rowId: state.assetRowId } : undefined;
  return (
    <Link to={target.assetFrom} state={returnState} className="motion-fast inline-flex w-fit items-center gap-1 text-[13px] text-muted transition-colors hover:text-fg">
      <ChevronLeft size={14} aria-hidden />{t(`assetReturn.${key}`)}
    </Link>
  );
}
