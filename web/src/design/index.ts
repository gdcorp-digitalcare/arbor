// The design system's kit: the atoms, read only through roles and the tokens.
// Importing it brings in the tokens, the layouts, the theme and the ground
// (design.css) and the theme's fonts (fonts.ts).
import './design.css';
import './fonts';

export { cn } from './cn';
export { Icon, type IconGlyph, type IconProps, type IconSize } from './icons';
export { Text, Label, Title, Figure, type TextProps, type TextSize, type TextTone, type TextWeight, type LabelProps, type TitleProps, type FigureProps } from './Text';
export { Stack, Row, type StackProps, type RowProps, type Gap, type Align, type Justify } from './Layout';
export { CardGrid, Card, type CardGridProps, type CardProps } from './CardGrid';
export { Button, IconButton, type ButtonProps, type IconButtonProps } from './Button';
export { ActionBar, type ActionBarProps } from './ActionBar';
export { Tooltip, TOOLTIP_DELAY_MS, TOOLTIP_WARM_MS, type TooltipProps } from './Tooltip';
export { Status, type StatusProps, type StatusTone } from './Status';
export { RefreshMark, agoWords, useNow, type RefreshMarkProps } from './RefreshMark';
export { PageHead, PageIntro, type PageHeadProps, type PageIntroProps } from './PageHead';
export { Cyanotype, type CyanotypeProps } from './Cyanotype';
export { CodeList, type CodeListProps } from './CodeList';
export { Command, CopyButton, type CommandProps } from './Command';
export { AgentPrompt, type AgentPromptProps } from './AgentPrompt';
export { Markdown, safeHref, type MarkdownProps } from './Markdown';
export { ChangeGuide, type ChangeGuideProps, type ChangeStep } from './ChangeGuide';
export { Tabs, TabPanel, type TabsProps, type TabItem, type TabPanelProps } from './Tabs';
export { Tag, Count, type TagProps, type TagTone, type CountProps } from './Tag';
export { Field, TextInput, Switch, Segmented, type FieldProps, type TextInputProps, type SwitchProps, type SegmentedProps, type SegmentedOption } from './Field';
export { RingsGround, type RingsGroundProps } from './RingsGround';
export { ThemeSwitch, useTheme, useScheme, setTheme, applyTheme, readTheme, schemeOf, THEME_KEY, type ThemeChoice, type Scheme } from './ThemeSwitch';
export { Panel, type PanelProps } from './Panel';
export { Avatar, type AvatarProps } from './Avatar';
export {
  Drawer, DrawerHead, DrawerTabs, DrawerBody, DrawerSection, DrawerFacts, DrawerFact, DrawerFigures, DrawerList, DrawerDocument, DrawerForm, DrawerFoot,
  type DrawerProps, type DrawerHeadProps, type DrawerTabsProps, type DrawerSectionProps, type DrawerDocumentProps, type DrawerFootProps,
} from './Drawer';
export { JsonInput, type JsonInputProps } from './JsonInput';
export type { JsonError } from './editor/jsonErrors';
// Values: one fact each, rendered the same way everywhere (values/).
export { Id, type IdProps } from './values/Id';
export { Ref, type RefProps } from './values/Ref';
export { EntityRef, entityRoute, type EntityKind, type EntityRefProps } from './values/EntityRef';
export { Time, type TimeProps } from './values/Time';
export { Deadline, DEADLINE_SOON_MS, type DeadlineProps } from './values/Deadline';
export { Retry, retryWords, type RetryProps } from './values/Retry';
export { Duration, type DurationProps } from './values/Duration';
export { Money, type MoneyProps } from './values/Money';
export { Tokens, type TokensProps } from './values/Tokens';
export { Bytes, type BytesProps } from './values/Bytes';
export { Num, type NumProps } from './values/Num';
export { ActorName, type ActorNameProps, type Lane } from './values/ActorName';
export { Participant, type ParticipantProps } from './values/Participant';
export { Ring, type RingProps } from './values/Ring';
export { Core, type CoreProps, type CoreMark } from './values/Core';
export type { InkTone, ValueSize, Emphasis } from './values/common';
// The icons of our own beyond Ring and Core (marks.tsx): the hazard tag, shaped like a Tabler icon, and the IdTag.
export { HazardTag, IdTag, TreeBranch, type GlyphProps, type IdTagProps, type TreeBranchProps } from './marks';
// an actor's kind as a mark (established glyphs, through icons.ts), instanced drawn as a stack
export { KindMark, kindWords, type ActorKind, type KindMarkProps } from './KindMark';
// The shell: the console's one global layout (shell/): the frame, its bar and breadcrumb, its rail, and the rail's remembered state.
export { Shell, type ShellProps } from './shell/Shell';
export { Bar, PaletteTrigger, type BarProps, type PaletteTriggerProps } from './shell/Bar';
export { EnvChip, EnvCrumb, envColourOf, type EnvChipProps, type EnvColour } from './shell/EnvChip';
export { Breadcrumb, type BreadcrumbProps, type Crumb, type CrumbSwitcher, type CrumbListItem } from './shell/Breadcrumb';
export { Rail, type RailProps, type RailItem, type Vital } from './shell/Rail';
export { useShell, type ShellInfo } from './shell/context';
export { useShellState, clampWidth, parseShellState, RAIL_WIDTH, RAIL_MIN, RAIL_MAX, RAIL_STEP, type ShellState, type ShellStateHandle, type ShellStateOptions } from './shell/state';
