import type { Entity, Project } from '@backend/domain';
import type { Entry } from '@backend/features/navigation';
import { groupByEntity } from './entity-groups';

const entity = (id: string, parentId = '') => ({ id, parentId, name: id }) as Entity;
const folder = (name: string, projectId?: string) =>
  ({
    path: 'projects/' + name,
    name,
    folder: true,
    project: projectId ? { id: projectId } : null,
  }) as Entry;

describe('groupByEntity', () => {
  const entries = [folder('#ARCHIVE'), folder('Loader', 'p1'), folder('Loose', 'p2')];
  const entities = [entity('acme'), entity('platform', 'acme')];
  const projects = [{ id: 'p1', entity: entity('platform') }, { id: 'p2' }] as Project[];
  const shown = (closed: string[]) =>
    groupByEntity(entries, entities, projects, new Set(closed)).map(
      (row) => `${row.level} ${row.entry.name}`,
    );

  it('nests projects under their entity and ends with the unknown ones', () => {
    expect(shown([])).toEqual([
      '0 #ARCHIVE',
      '0 acme',
      '1 platform',
      '2 Loader',
      '0 unknown',
      '1 Loose',
    ]);
  });

  it('hides what a closed group holds', () => {
    expect(shown(['@entity:acme', '@entity:'])).toEqual(['0 #ARCHIVE', '0 acme', '0 unknown']);
  });
});
