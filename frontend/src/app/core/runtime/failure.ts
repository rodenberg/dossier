/** A failure readable by the interface: its kind and a message for people. */
export interface Failure {
  kind: string;
  message: string;
}

/**
 * Reads the failure out of a rejected binding call. Typed failures arrive as
 * JSON in the error message; anything else becomes an unknown failure.
 */
export function readFailure(error: unknown): Failure {
  const message = error instanceof Error ? error.message : String(error);
  try {
    const parsed = JSON.parse(message) as Partial<Failure>;
    if (typeof parsed.message === 'string' && typeof parsed.kind === 'string') {
      return { kind: parsed.kind, message: parsed.message };
    }
  } catch {
    // Not a typed failure.
  }
  return { kind: 'unknown', message };
}
