import { Events } from '@wailsio/runtime';

/**
 * Subscribes to an event emitted by the Go backend and returns the function
 * that unsubscribes.
 */
export function onRuntimeEvent<Payload>(
  name: string,
  callback: (payload: Payload) => void,
): () => void {
  return Events.On(name, (event) => callback(event.data as Payload));
}
