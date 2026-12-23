export type Check<T> = (value: unknown) => value is T;
export type Decoded<C> = C extends Check<infer T> ? T : never;

export function record(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

export function shape<S extends Record<string, Check<unknown>>>(schema: S): Check<{ [K in keyof S]: Decoded<S[K]> }> {
  const fields = Object.entries(schema);
  return (value): value is { [K in keyof S]: Decoded<S[K]> } =>
    record(value) && Object.keys(value).length === fields.length &&
    fields.every(([name, check]) => Object.hasOwn(value, name) && check(value[name]));
}

export function oneOf<const T extends string | boolean>(...values: T[]): Check<T> {
  return (value): value is T => values.some(option => value === option);
}

export function nullable<T>(check: Check<T>): Check<T | null> {
  return (value): value is T | null => value === null || check(value);
}

export function array<T>(check: Check<T>): Check<T[]> {
  return (value): value is T[] => Array.isArray(value) && value.every(check);
}

export function decode<T>(check: Check<T>, value: unknown): T {
  if (!check(value)) throw new Error("Invalid directory data");
  return value;
}

export const isCount: Check<number> = (value): value is number =>
  typeof value === "number" && Number.isSafeInteger(value) && value >= 0;
export const isText: Check<string> = (value): value is string =>
  typeof value === "string" && !!value.trim() && !value.includes("\0");
export const isTime: Check<string> = (value): value is string =>
  typeof value === "string" && /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,9})?Z$/.test(value) &&
  Number.isFinite(Date.parse(value)) && new Date(value).toISOString().slice(0, 19) === value.slice(0, 19);

export function isUUID(value: unknown): value is string {
  return typeof value === "string" && /^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i.test(value);
}
