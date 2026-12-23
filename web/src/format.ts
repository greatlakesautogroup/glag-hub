export function initials(name: string) {
  const [first, ...rest] = name.trim().split(/\s+/);
  return (first[0] + (rest.at(-1)?.[0] ?? "")).toUpperCase();
}

export function displayDate(value: string, withTime = true) {
  return new Date(value).toLocaleString(undefined, {
    dateStyle: "medium",
    timeStyle: withTime ? "short" : undefined,
  });
}
