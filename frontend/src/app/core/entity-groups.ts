import type { Entity, Project } from '@backend/domain';
import type { Entry } from '@backend/features/navigation';
import { entityAndAbove, entityTree } from './entity-tree';

/** The path of a group row; no file or folder starts like this. */
export const GROUP_PREFIX = '@entity:';

/** The group of projects without an entity. */
export const UNKNOWN = '';

/** A row of the projects folder that stands for an entity. */
export interface EntityGroup {
  /** Empty for the projects without one. */
  entityId: string;
  name: string;
  color: string;
}

/** One entry of the projects folder, with its place below that folder. */
export interface GroupedEntry {
  entry: Entry;
  /** Levels below a direct child of the projects folder. */
  level: number;
  group?: EntityGroup;
  /** A group that is closed. */
  closed?: boolean;
}

/**
 * The projects folder by entity: its plain folders, then each entity with the
 * entities and projects inside it, then the projects without one, then files.
 */
export function groupByEntity(
  entries: Entry[],
  entities: Entity[],
  projects: Project[],
  closed: ReadonlySet<string>,
): GroupedEntry[] {
  const owner = new Map(projects.map((project) => [project.id, project.entity?.id ?? UNKNOWN]));
  const members = new Map<string, Entry[]>();
  for (const entry of entries) {
    if (entry.project) {
      const entity = owner.get(entry.project.id) ?? UNKNOWN;
      members.set(entity, [...(members.get(entity) ?? []), entry]);
    }
  }
  // An archived entity shows only while it, or one inside it, has projects.
  const used = new Set([...members.keys()].flatMap((id) => entityAndAbove(entities, id)));
  const nodes = entityTree(entities.filter((entity) => !entity.archived || used.has(entity.id)));
  const rows: GroupedEntry[] = entries
    .filter((entry) => entry.folder && !entry.project)
    .map((entry) => ({ entry, level: 0 }));
  const add = (group: EntityGroup, level: number) => {
    const path = GROUP_PREFIX + group.entityId;
    const isClosed = closed.has(path);
    const entry = { path, name: group.name, label: group.name, folder: true, expandable: true };
    rows.push({ entry: entry as Entry, level, group, closed: isClosed });
  };
  const list = (entity: string, level: number) => {
    for (const entry of members.get(entity) ?? []) {
      rows.push({ entry, level });
    }
  };
  // The level of the closed group whose content is being skipped.
  let hiding = Infinity;
  for (const node of nodes) {
    if (node.depth > hiding) {
      continue;
    }
    hiding = Infinity;
    const { id, name, color } = node.entity;
    add({ entityId: id, name, color }, node.depth);
    if (closed.has(GROUP_PREFIX + id)) {
      hiding = node.depth;
      continue;
    }
    // Its own projects come before the entities inside it, which follow.
    list(id, node.depth + 1);
  }
  add({ entityId: UNKNOWN, name: 'unknown', color: '' }, 0);
  if (!closed.has(GROUP_PREFIX)) {
    list(UNKNOWN, 1);
  }
  return [
    ...rows,
    ...entries.filter((entry) => !entry.folder).map((entry) => ({ entry, level: 0 })),
  ];
}

/** The group paths that hold a project, so they can be opened to show it. */
export function groupsOf(entities: Entity[], entityId: string): string[] {
  return entityId
    ? entityAndAbove(entities, entityId).map((id) => GROUP_PREFIX + id)
    : [GROUP_PREFIX];
}
