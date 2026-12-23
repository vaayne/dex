import type { PluginManifest, PluginPackageView, PluginPermissions } from "../../api/generated/types.gen";
import { DrawerCard } from "./workbench";

type ModuleName = "sources" | "tools";

type PermissionView = { permissions: PluginPermissions; manifest?: PluginManifest };

const modules = ["sources", "tools"] as const;

function capabilities(view: PermissionView | undefined, module: ModuleName): string[] {
  const permissions = view?.permissions;
  const handlers = module === "sources" ? view?.manifest?.sources : undefined;
  const sources = module === "sources" ? permissions?.sources : undefined;
  const tools = module === "tools" ? permissions?.tools : undefined;
  const settings = sources ?? tools;
  const fetch = sources?.fetch?.targets ?? tools?.fetch;

  return [
    ...(handlers?.webhook ? ["Signed webhook"] : []),
    ...(handlers?.poll ? [`Poll every ${handlers.poll.intervalSeconds} s`] : []),
    ...(settings?.secrets.map((name) => `Credential ${name}`) ?? []),
    ...(fetch?.origins.flatMap(({ origin, methods }) => methods.map((method) => `${method} ${origin}`)) ??
      sources?.fetch?.origins.flatMap((origin) => [`GET ${origin}`, `HEAD ${origin}`]) ??
      []),
    ...((fetch ?? sources?.fetch)?.allowPrivateNetwork ? ["Private network access"] : []),
    ...(settings?.artifacts?.write ? ["Publish Artifacts"] : []),
    ...(tools?.tools.map(
      (name) =>
        `Tool ${name} · ${tools.alwaysApprove?.includes(name) ? "Approval on every call" : "Runs with a Bot grant"}`,
    ) ?? []),
  ];
}

export function ModulePermissions({ view, only }: { view: PluginPackageView; only?: ModuleName }) {
  return (
    <div className="space-y-3">
      {modules.map((module) => {
        if ((only && module !== only) || !view.permissions[module]) return null;

        const labels = capabilities(view, module);

        return (
          <DrawerCard key={module} className="space-y-2 break-words p-4 text-sm">
            <h4 className="font-semibold">{module === "sources" ? "Sources" : "Tools"}</h4>
            {labels.length ? (
              <ul className="list-disc space-y-1 pl-5">
                {labels.map((label) => (
                  <li key={label}>{label}</li>
                ))}
              </ul>
            ) : (
              <p>No additional permissions.</p>
            )}
          </DrawerCard>
        );
      })}
    </div>
  );
}

export function PermissionChanges({ before, after }: { before?: PermissionView; after: PluginPackageView }) {
  const changes = modules.flatMap((module) => {
    const previous = capabilities(before, module);
    const next = capabilities(after, module);
    const added = next.filter((item) => !previous.includes(item));
    const removed = previous.filter((item) => !next.includes(item));
    const addedModule = !before?.permissions[module] && Boolean(after.permissions[module]);
    const removedModule = Boolean(before?.permissions[module]) && !after.permissions[module];

    if (!added.length && !removed.length && !addedModule && !removedModule) return [];

    return [{ module, added, removed, addedModule, removedModule }];
  });

  if (!changes.length) return <p className="text-sm">No permission changes.</p>;

  return (
    <div className="space-y-3">
      {changes.map(({ module, added, removed, addedModule, removedModule }) => (
        <DrawerCard key={module} className="space-y-2 break-words p-4 text-sm">
          <h4 className="font-semibold">{module === "sources" ? "Sources" : "Tools"}</h4>
          {addedModule ? <p>Module added</p> : null}
          {removedModule ? <p>Module removed</p> : null}
          {added.length ? <ChangeList label="Added" items={added} /> : null}
          {removed.length ? <ChangeList label="Removed" items={removed} /> : null}
        </DrawerCard>
      ))}
    </div>
  );
}

function ChangeList({ label, items }: { label: string; items: string[] }) {
  return (
    <div>
      <p className="font-medium">{label}</p>
      <ul className="list-disc space-y-1 pl-5">
        {items.map((item) => (
          <li key={item}>{item}</li>
        ))}
      </ul>
    </div>
  );
}
