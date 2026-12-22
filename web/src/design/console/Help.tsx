/*
 * Section help: a small info button on a section's head opens a drawer of reference for that section (what the
 * section shows, and the words it uses). The pattern for every page: the page keeps its topics in a table, puts a
 * HelpButton beside a head and one HelpDrawer at its foot. The open topic is in the query string (`?help=`), so it
 * can be linked to and Back closes it.
 */
import { Drawer, DrawerBody, DrawerHead, DrawerSection, IconButton, Text } from '..';
import { Info } from '../icons';
import { useQueryState } from './query';
import s from './Help.module.css';

/** The query key of the open topic. */
export const HELP = 'help';

export interface HelpTopic {
  /** The section's name, the drawer's title. */
  title: string;
  /** What the section shows, in a sentence or two. */
  lead: string;
  /** The words the section uses, each with its meaning. */
  terms?: [string, string][];
}

export function HelpButton({ topic, title }: { topic: string; title: string }) {
  const q = useQueryState();
  return <span className={s.button}><IconButton icon={Info} size="sm" label={`About ${title}`} onClick={() => q.set({ [HELP]: topic })} /></span>;
}

export function HelpDrawer({ topics }: { topics: Record<string, HelpTopic> }) {
  const q = useQueryState();
  const t = topics[q.get(HELP) ?? ''];
  return (
    <Drawer open={!!t} onClose={() => q.close(HELP)}>
      {t && (
        <>
          <DrawerHead kind="Reference" title={t.title} />
          <DrawerBody>
            <DrawerSection><Text as="p">{t.lead}</Text></DrawerSection>
            {t.terms && t.terms.length > 0 && (
              <DrawerSection title="Terms">
                <dl className={s.terms}>
                  {t.terms.map(([term, means]) => (
                    <div key={term} className={s.term}>
                      <dt><Text size="sm" weight="medium">{term}</Text></dt>
                      <dd><Text size="sm" tone="secondary">{means}</Text></dd>
                    </div>
                  ))}
                </dl>
              </DrawerSection>
            )}
          </DrawerBody>
        </>
      )}
    </Drawer>
  );
}
