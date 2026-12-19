import { readFailure } from './failure';

describe('readFailure', () => {
  it('reads a typed failure out of a rejected binding call', () => {
    const error = new Error(
      JSON.stringify({ kind: 'NAME_TAKEN', message: '"Scope.md" already exists in this folder.' }),
    );
    expect(readFailure(error)).toEqual({
      kind: 'NAME_TAKEN',
      message: '"Scope.md" already exists in this folder.',
    });
  });

  it('keeps the text of an error that is not a typed failure', () => {
    expect(readFailure(new Error('connection lost'))).toEqual({
      kind: 'unknown',
      message: 'connection lost',
    });
    expect(readFailure('plain text')).toEqual({ kind: 'unknown', message: 'plain text' });
  });

  it('does not take other JSON for a failure', () => {
    expect(readFailure(new Error('{"code":3}'))).toEqual({
      kind: 'unknown',
      message: '{"code":3}',
    });
  });
});
