// The kit's icons: the one file that imports @tabler/icons-react. A component
// names an icon by its plain name from here, so the set the console uses stays
// small and can be read in one place. Add a name here before using a new icon.
import { createElement } from 'react';
import type { TablerIcon } from '@tabler/icons-react';

export {
  IconPlus as Plus,
  IconX as X,
  IconCheck as Check,
  IconChevronRight as ChevronRight,
  IconChevronLeft as ChevronLeft,
  IconMenu2 as Menu,
  IconChevronDown as ChevronDown,
  IconSearch as Search,
  IconCopy as Copy,
  IconDots as Dots,
  IconGitFork as GitFork,
  IconTrash as Trash,
  IconRefresh as Refresh,
  IconSun as Sun,
  IconMoon as Moon,
  IconDeviceDesktop as Device,
  // the three kinds of what waits on a human, one symbol each wherever they appear: a held call, a failure, a park
  IconHandStop as Held,
  IconAlertTriangle as Alert,
  IconPlayerPause as Pause,
  IconArrowRight as ArrowRight,
  IconSend as Send,
  IconCoin as Coin,
  IconClock as Clock,
  IconLayoutGrid as LayoutGrid,
  // filled: the outline square reads as a checkbox (the owner, 2026-11-08)
  IconPlayerStopFilled as Stop,
  IconArchive as Archive,
  // a session's participants as a count beside the mark (the app's session rows)
  IconUsers as People,
  // an actor's kind (KindMark): a plain actor a block, an agent the sparkle models are shown with, a relay a fan-out, a2a a plug
  IconCube as KindActor,
  IconSparkles as KindAgent,
  IconArrowsSplit2 as KindRelay,
  IconPlugConnected as KindA2a,
  // a graph's view controls (the Topology's canvas): zoom in, zoom out, fit the drawing to the canvas
  IconZoomIn as ZoomIn,
  IconZoomOut as ZoomOut,
  IconFocusCentered as Fit,
  // what fails outside any session (the environment's Needs me): a webhook dead-lettering, a schedule failing, a provider's breaker open, a node's warning, a store unreachable
  IconWebhook as Webhook,
  IconCalendarEvent as Schedule,
  IconPlugConnectedX as ProviderDown,
  IconServer as Server,
  IconDatabase as Database,
  // a ledger step's kind (the session's Ledger), beside Held, Alert, Pause and Send above: what mattered most in the step
  IconInbox as Consumed,
  IconTool as Called,
  IconMessageReply as Replied,
  IconGitBranch as Spawned,
  IconLink as Bound,
  IconNote as Remembered,
  IconCircleX as Closed,
  IconBan as Refused,
  IconTag as LabelSet,
  // the Ledger's verbs on a step beside GitFork: try a change here (a probe), keep as a case
  IconAdjustments as TryChange,
  IconBookmark as Keep,
  // the Ledger's filters at a phone's width, and its new-steps pill
  IconFilter as Filter,
  IconArrowDown as ArrowDown,
  // the actor's page: unpark resumes a parked actor
  IconPlayerPlay as Play,
  // the app's Quality components, one symbol each wherever they appear: an eval a checklist, a monitor an eye (off: the eye struck), an experiment a flask, a benchmark a gauge, a probe a test tube
  IconChecklist as Eval,
  IconEye as Monitor,
  IconEyeOff as MonitorOff,
  IconFlask as Experiment,
  IconGauge as Benchmark,
  IconTestPipe as Probe,
  // the session's Chat: a blob a message carried, inline; a participant's join and leave as quiet lines
  IconPaperclip as Attachment,
  IconUserPlus as Joined,
  IconUserMinus as Left,
  // the session's Diagnostics: a trace opened in the exporter's tool, outside the console
  IconExternalLink as External,
  // connections: a held call waiting on a person to connect a provider (Connect opens its authorize link); revoke a connection
  IconPlug as Connect,
  IconUnlink as Revoke,
  // an actor bound to a participant (its principal), and a step that acted for one: the person, shielded
  IconUserShield as ActsFor,
  // the secret plane: a secret's record (never its value), rotate it
  IconKey as Secret,
  IconRotate as Rotate,
  // a page's intro (PageIntro): what the page is, said as a quiet note
  IconInfoCircle as Info,
  // a row's peek: the drawer from the side, beside the row's own link to its page
  IconLayoutSidebarRight as Peek,
} from '@tabler/icons-react';

/** An icon from the set above, as a component accepts it (`icon={Plus}`). */
export type IconGlyph = TablerIcon;

export type IconSize = 'xs' | 'sm' | 'md' | 'lg';

/**
 * The icon sizes in px. These repeat --icon-xs … --icon-lg from tokens.css,
 * because a Tabler icon takes its size as a number, not a custom property.
 * Change both together.
 */
const ICON_PX: Record<IconSize, number> = { xs: 12, sm: 14, md: 16, lg: 20 };

export interface IconProps {
  icon: IconGlyph;
  /** xs inside a label or a tag, sm in a small control, md inline (default), lg in the nav. */
  size?: IconSize;
}

/**
 * An atom: one icon at a token size, drawn in the current text colour and
 * hidden from assistive technology (the control or the text beside it names it).
 * A filled Tabler icon takes the colour as its fill and ignores the stroke.
 */
export function Icon({ icon, size = 'md' }: IconProps) {
  return createElement(icon, { size: ICON_PX[size], stroke: 1.5, color: 'currentColor', 'aria-hidden': true, focusable: false });
}
