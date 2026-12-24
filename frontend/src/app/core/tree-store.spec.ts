import { TestBed } from '@angular/core/testing';
import { signal } from '@angular/core';
import { vi } from 'vitest';
import { CatalogStore } from './catalog-store';
import { TreeStore } from './tree-store';
import { WorkspaceStore } from './workspace-store';

const { list, layout } = vi.hoisted(() => ({ list: vi.fn(), layout: vi.fn() }));
vi.mock('@wailsio/runtime', () => ({
  Events: { On: vi.fn() },
  Call: {
    ByID: (_method: number, ...parameters: unknown[]) =>
      parameters.length ? list(...parameters) : layout(),
  },
}));

describe('TreeStore', () => {
  const sequence = signal(1);
  let entities: unknown[] = [];
  beforeEach(() => {
    sequence.set(1);
    entities = [];
    list.mockReset();
    layout.mockReset().mockResolvedValue({ sidebarWidth: 250, expanded: [] });
    TestBed.configureTestingModule({
      providers: [
        {
          provide: WorkspaceStore,
          useValue: {
            sequence,
            open: () => true,
            state: () => ({ paths: { projects: 'Projects' } }),
          },
        },
        {
          provide: CatalogStore,
          useValue: {
            reload: () => Promise.resolve(),
            entities: () => entities,
            projects: () => [],
          },
        },
      ],
    });
  });

  it('groups the projects folder even when the setting differs in case', async () => {
    entities = [{ id: 'acme', parentId: '', name: 'Acme' }];
    const tree = TestBed.inject(TreeStore);
    list.mockImplementation((folder: string) =>
      Promise.resolve({
        sequence: 1,
        total: 1,
        entries: [{ path: folder ? 'projects/notes.md' : 'projects', folder: !folder }],
      }),
    );
    await tree.start();
    await tree.expand('projects');
    expect(tree.rows().map((row) => row.group?.name ?? row.entry.path)).toEqual([
      'projects',
      'Acme',
      'unknown',
      'projects/notes.md',
    ]);
  });

  it('loads a branch beyond the first 2000 items', async () => {
    const tree = TestBed.inject(TreeStore);
    list.mockImplementation((_folder: string, offset: number, limit: number) =>
      Promise.resolve({
        sequence: 1,
        total: 2001,
        entries: Array.from({ length: Math.min(2001 - offset, limit) }, (_, index) => ({
          path: String(index + offset),
        })),
      }),
    );
    await tree.start();
    expect(list).toHaveBeenLastCalledWith('', 2000, 2000);
    expect(tree.rows()).toHaveLength(2001);
    expect(tree.find('2000')).toBeDefined();
  });

  it('drops a delayed layout from the previous workspace', async () => {
    const tree = TestBed.inject(TreeStore);
    let finish!: () => void;
    layout.mockReturnValueOnce(
      new Promise((resolve) => {
        finish = () => resolve({ sidebarWidth: 400, expanded: ['old'] });
      }),
    );
    const previous = tree.start();
    sequence.set(2);
    list.mockResolvedValue({ sequence: 2, total: 1, entries: [{ path: 'current' }] });
    await tree.start();
    finish();
    await previous;
    expect(tree.sidebarWidth()).toBe(250);
    expect(tree.expanded().size).toBe(0);
    expect(tree.find('current')).toBeDefined();
    expect(list).toHaveBeenCalledTimes(1);
  });
});
