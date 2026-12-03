const session = `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`;
let serial = 0;

export function extensionRequestId(): string {
  return `extension-${session}-${++serial}`;
}
