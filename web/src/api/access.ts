import { array, decode, isCount, isText, isUUID, nullable, oneOf, shape, type Decoded } from "./validation.ts";
import { checkCatalog, isUser, isUserId, type Owner, type User } from "./directory.ts";
import { accessPath, sessionRequest } from "./request.ts";
import { hasDuplicateGrant, isGrant, isRole, scopeValue, type Grant, type Scope } from "./grants.ts";

export { accessPath };

const rooftop = shape({ id: isUUID, name: isText });
const dealership = shape({ id: isUUID, name: isText, rooftopId: isUUID });
const isString = (value: unknown): value is string => typeof value === "string" && !value.includes("\0");
export const isPlacement = shape({ dealershipId: isUUID, revision: isCount, googlePath: isString, entraOffice: isString });
export type Placement = Decoded<typeof isPlacement>;
const directory = shape({
  actorId: isUserId, roles: array(isRole), rooftops: array(rooftop), dealerships: array(dealership),
  placements: array(isPlacement), domains: nullable(array(shape({ provider: oneOf("google", "entra"), name: isText }))),
});
type Rooftop = Decoded<typeof rooftop>;
type Dealership = Decoded<typeof dealership>;
export type Directory = Decoded<typeof directory>;

export type Session = {
  actorId: string; signedInAt: string; signal: AbortSignal; refresh: () => void; expire: () => void; catalog?: Directory;
};

type GrantChange = Owner & { after: Grant[] };
type Registration = { name: string };
const change = shape({ userId: isUserId, revision: isCount, accountRevision: isCount, after: array(isGrant) });

export function accessRequest(session: Session, path: typeof accessPath): Promise<Directory>;
export function accessRequest(session: Session, path: typeof accessPath, body: GrantChange): Promise<User>;
export function accessRequest(session: Session, path: "/api/rooftops", body: Registration): Promise<Rooftop>;
export function accessRequest(session: Session, path: "/api/dealerships", body: Registration & { rooftopId: string }): Promise<Dealership>;
export async function accessRequest(session: Session, path: string, body?: object): Promise<unknown> {
  if (path === accessPath && body) {
    const update = decode(change, body);
    if (hasDuplicateGrant(update.after)) throw new Error("Duplicate grants");
    const user = decode(isUser, await sessionRequest(session, path, update));
    if (user.id !== update.userId || user.accountRevision !== update.accountRevision) throw new Error("Unexpected user");
    checkCatalog(user, session.catalog);
    return user;
  }
  const result = await sessionRequest(session, path, body);
  if (path === "/api/rooftops") return decode(rooftop, result);
  if (path === "/api/dealerships") return decode(dealership, result);
  const data = decode(directory, result);
  const sites = new Set(data.rooftops.map(site => site.id));
  const stores = new Set(data.dealerships.map(store => store.id));
  if (sites.size !== data.rooftops.length || data.dealerships.some(store => !sites.has(store.rooftopId)) ||
      stores.size !== data.dealerships.length ||
      new Set(data.placements.map(p => p.dealershipId)).size !== data.placements.length ||
      data.placements.some(p => !p.revision || !stores.has(p.dealershipId)) ||
      new Set(data.roles.map(role => role.code)).size !== data.roles.length) {
    throw new Error("Invalid catalog");
  }
  return data;
}

export function scopeOptions({ rooftops, dealerships }: Directory) {
  const sites = new Map(rooftops.map(({ id, name }) => [id, name]));
  const sizes = new Map<string, number>();
  for (const { rooftopId } of dealerships) sizes.set(rooftopId, (sizes.get(rooftopId) ?? 0) + 1);
  const count = (n: number) => n.toLocaleString() + (n === 1 ? " dealership" : " dealerships");
  const coverage = rooftops.length + (rooftops.length === 1 ? " rooftop" : " rooftops") + " · " + count(dealerships.length);
  const options: { scope: Scope; label: string; group: string; coverage: string }[] = [
    { scope: { kind: "global" }, label: "Global", group: "Organization", coverage: "Entire Hub · " + coverage },
    { scope: { kind: "corporate" }, label: "Corporate · All dealerships", group: "Organization", coverage },
    ...rooftops.map(({ id, name }) => ({
      scope: { kind: "rooftop", id } satisfies Scope, label: "Rooftop · " + name, group: "Rooftops",
      coverage: name + " · " + count(sizes.get(id) ?? 0),
    })),
    ...dealerships.map(({ id, name, rooftopId }) => ({
      scope: { kind: "dealership", id } satisfies Scope, label: `Dealership · ${sites.get(rooftopId)} / ${name}`,
      group: "Dealerships", coverage: sites.get(rooftopId) + " / " + name + " only",
    })),
  ];
  return options.map(option => ({ ...option, value: scopeValue(option.scope) }));
}

export function registered<T extends Rooftop>(locations: T[], saved: T) {
  return [...locations.filter(item => item.id !== saved.id), saved]
    .sort((a, b) => a.name.localeCompare(b.name));
}
