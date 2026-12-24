import type { Entity } from '@backend/domain';
import { entityAndAbove, entityTree } from './entity-tree';

const entity = (id: string, parentId = '') => ({ id, parentId, name: id }) as Entity;

describe('entityTree', () => {
  const entities = [entity('loader', 'platform'), entity('acme'), entity('platform', 'acme')];

  it('lists each entity under its parent', () => {
    expect(entityTree(entities).map((node) => [node.entity.id, node.depth])).toEqual([
      ['acme', 0],
      ['platform', 1],
      ['loader', 2],
    ]);
  });

  it('names an entity and everything above it', () => {
    expect(entityAndAbove(entities, 'loader')).toEqual(['loader', 'platform', 'acme']);
    expect(entityAndAbove(entities, '')).toEqual([]);
  });
});
