import {
  ArrowLeft, ArrowRight, Bell, BellOff, Calendar, CalendarDays, Camera, Check, CircleAlert, CircleHelp, CircleUser, CreditCard, Download, Ellipsis,
  EllipsisVertical, Eye, EyeOff, FastForward, Folder, Heart, HeartOff, House, Image, Info, Lock, LockOpen, Mail, MapPin, Menu, Paperclip, Pause,
  Pencil, Phone, Play, Plus, Printer, RefreshCw, Rewind, Search, Send, Settings, Share2, ShoppingCart, SkipBack, SkipForward, Smartphone, Square,
  Star, StarHalf, StarOff, Trash2, TriangleAlert, Upload, User, Volume, Volume1, Volume2, VolumeOff, X, type LucideIcon,
} from 'lucide-react';

/**
 * The basic catalog's icon names, drawn with the console's own icon set. The catalog's own Icon draws
 * them with the Material Icons font, which the console does not load (it must work without internet).
 */
export const icons: Record<string, LucideIcon> = {
  accountCircle: CircleUser, add: Plus, arrowBack: ArrowLeft, arrowForward: ArrowRight, attachFile: Paperclip, calendarToday: Calendar,
  call: Phone, camera: Camera, check: Check, close: X, delete: Trash2, download: Download, edit: Pencil, event: CalendarDays,
  error: CircleAlert, fastForward: FastForward, favorite: Heart, favoriteOff: HeartOff, folder: Folder, help: CircleHelp, home: House,
  info: Info, locationOn: MapPin, lock: Lock, lockOpen: LockOpen, mail: Mail, menu: Menu, moreVert: EllipsisVertical, moreHoriz: Ellipsis,
  notificationsOff: BellOff, notifications: Bell, pause: Pause, payment: CreditCard, person: User, phone: Smartphone, photo: Image,
  play: Play, print: Printer, refresh: RefreshCw, rewind: Rewind, search: Search, send: Send, settings: Settings, share: Share2,
  shoppingCart: ShoppingCart, skipNext: SkipForward, skipPrevious: SkipBack, star: Star, starHalf: StarHalf, starOff: StarOff, stop: Square,
  upload: Upload, visibility: Eye, visibilityOff: EyeOff, volumeDown: Volume1, volumeMute: Volume, volumeOff: VolumeOff, volumeUp: Volume2,
  warning: TriangleAlert,
};

const toneClass: Record<string, string> = {
  error: 'text-bad', warning: 'text-warn', check: 'text-ok', info: 'text-info',
};

/** An icon by its catalog name, or a single SVG path (the catalog's `{svgPath}` form). */
/** An icon by its A2UI name; `inherit` takes the surrounding color instead of the icon's own tone. */
export function IconView({ name, size = 16, inherit = false }: { name: string | { svgPath: string } | undefined; size?: number; inherit?: boolean }) {
  if (typeof name === 'object' && name !== null) {
    return (
      <svg viewBox="0 0 24 24" width={size} height={size} aria-hidden className="inline-block shrink-0 align-[-3px]" fill="currentColor">
        <path d={name.svgPath} />
      </svg>
    );
  }
  const Glyph = name ? icons[name] : undefined;
  if (!Glyph) return null;
  return <Glyph size={size} aria-hidden className={`inline-block shrink-0 align-[-3px] ${inherit ? '' : (toneClass[name ?? ''] ?? 'text-muted')}`} />;
}
