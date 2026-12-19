/** One parsed server-sent event. */
interface SseEvent {
  event: string;
  data: string;
}

/**
 * An incremental parser for a `text/event-stream` body. Chunks may end anywhere: inside an event,
 * between the two newlines that close it, or in the middle of a multi-byte character, so bytes go
 * through a streaming TextDecoder and text is only cut into events at a blank line.
 */
export function createSseParser(onEvent: (event: SseEvent) => void) {
  const decoder = new TextDecoder();
  let buffer = '';
  // A "\r" at the end of a chunk may be the first half of "\r\n"; hold it until the next chunk.
  let heldCR = false;

  function dispatch(block: string) {
    let event = 'message';
    const data: string[] = [];
    for (const line of block.split('\n')) {
      if (line === '' || line.startsWith(':')) continue;
      const colon = line.indexOf(':');
      const field = colon === -1 ? line : line.slice(0, colon);
      let value = colon === -1 ? '' : line.slice(colon + 1);
      if (value.startsWith(' ')) value = value.slice(1);
      if (field === 'event') event = value;
      else if (field === 'data') data.push(value);
    }
    if (data.length > 0) onEvent({ event, data: data.join('\n') });
  }

  return {
    push(chunk: Uint8Array) {
      let text = (heldCR ? '\r' : '') + decoder.decode(chunk, { stream: true });
      heldCR = text.endsWith('\r');
      if (heldCR) text = text.slice(0, -1);
      buffer += text.replace(/\r\n?/g, '\n');
      for (let boundary = buffer.indexOf('\n\n'); boundary !== -1; boundary = buffer.indexOf('\n\n')) {
        const block = buffer.slice(0, boundary);
        buffer = buffer.slice(boundary + 2);
        dispatch(block);
      }
    },
    flush() {
      const tail = (heldCR ? '\r' : '') + decoder.decode();
      heldCR = false;
      buffer += tail.replace(/\r\n?/g, '\n');
      for (let boundary = buffer.indexOf('\n\n'); boundary !== -1; boundary = buffer.indexOf('\n\n')) {
        const block = buffer.slice(0, boundary);
        buffer = buffer.slice(boundary + 2);
        dispatch(block);
      }
      if (buffer !== '') {
        dispatch(buffer);
        buffer = '';
      }
    },
  };
}
