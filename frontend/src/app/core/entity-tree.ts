import type { Entity } from '@backend/domain';

/** An entity with how deep it sits below the top. */
export interface EntityNode {
  entity: Entity;
  depth: number;
}

/** The entities, each followed by the ones inside it, keeping their order. */
export function entityTree(entities: Entity[]): EntityNode[] {
  const known = new Set(entities.map((entity) => entity.id));
  const nodes: EntityNode[] = [];
  const add = (parentId: string, depth: number) => {
    for (const entity of entities) {
      // A parent that is not in the list leaves its children at the top.
      const above = known.has(entity.parentId) ? entity.parentId : '';
      if (above === parentId) {
        nodes.push({ entity, depth });
        add(entity.id, depth + 1);
      }
    }
  };
  add('', 0);
  return nodes;
}

/** An entity and every entity above it, nearest first. */
export function entityAndAbove(entities: Entity[], identifier: string): string[] {
  const chain: string[] = [];
  let current = identifier;
  while (current && !chain.includes(current)) {
    chain.push(current);
    current = entities.find((entity) => entity.id === current)?.parentId ?? '';
  }
  return chain;
}

/** The indentation of a name inside a plain select. */
export function indented(node: EntityNode): string {
  return '\u00a0\u00a0\u00a0'.repeat(node.depth) + node.entity.name;
}
