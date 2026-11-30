import { Button, Tabs } from "@heroui/react";
import { useState } from "react";

import { PERSONAL_RESOURCES, useAPI, useQuery } from "./api";
import { MachineCard } from "./machine-card";
import { MachineAccess } from "./machine-access";
import { PoolCard } from "./pool-card";
import { ResourceList, useResourcePage } from "./resource-page";
import { useBatch } from "./batches";
import { useI18n } from "./preferences";
import type { Field } from "./ui";
import { Editor, Failure, Inspect, Loading, Title } from "./ui";
import { Icon } from "./icons";
import { useSessionUser } from "./session";
import { newResourceId } from "./resource-id";

const sandbox = [
  { key: "auto", label: "Automatisch" },
  { key: "microvm", label: "MicroVM" },
  { key: "bwrap", label: "bwrap + cgroups" },
  { key: "none", label: "Nur Auto-Approval" },
];

export function Machines({ personal = false }: { personal?: boolean }) {
  const { t } = useI18n();
  const user = useSessionUser();

  const resource = useResourcePage(personal ? PERSONAL_RESOURCES : undefined);
  const { api, data, remove } = resource;
  const machines = useBatch(data?.machines ?? []);
  const pools = useBatch(data?.pools ?? []);
  const [editing, setEditing] = useState<Record<string, unknown> | null>(null);
  const [poolEditor, setPoolEditor] = useState<{ id?: string } | null>(null);
  const fields: Field[] = [
    { key: "name", label: "Name", required: true },
    { key: "host", label: "Host", required: true },
    { key: "port", label: "SSH-Port", type: "number" },
    { key: "user", label: t("Benutzer"), required: true },
    {
      key: "jumpHostOnly",
      label: t("Nur als Jump-Host verwenden"),
      type: "check",
      description: t(
        "Diese Maschine dient ausschließlich als SSH-Zwischenstation. Gearbeitet wird auf den Zielmaschinen.",
      ),
    },
    {
      key: "workspaceRoot",
      label: t("Persistentes Projektverzeichnis"),
      required: true,
      placeholder: "~/.local/share/zentrale/projects",
      description: t(
        "Alle neuen Projekte erhalten hier automatisch einen eigenen Ordner. ~/ bezieht sich auf den SSH-Benutzer.",
      ),
    },
    {
      key: "keyId",
      label: t("SSH-Schlüssel"),
      type: "select",
      required: true,
      options: data?.sshKeys
        .filter(
          (key) =>
            key.canDelete ||
            (key.purpose === "machine" && key.purposeId === editing?.id) ||
            key.id === Number(editing?.keyId),
        )
        .map((k) => ({
          key: String(k.id),
          label: k.name || t("Schlüssel {id}", { id: k.id ?? "" }),
        })),
    },
    {
      key: "jumps",
      label: t("Jump-Hosts (in Reihenfolge)"),
      type: "multi",
      options: data?.machines
        .filter((m) => m.id !== editing?.id)
        .map((m) => ({ key: m.id, label: m.name })),
    },
    {
      key: "sandbox",
      label: "Sandbox",
      type: "select",
      options: sandbox,
      description: t(
        "Automatisch erfordert eine VM. Fehlen die Voraussetzungen, wird die Ausführung gestoppt.",
      ),
    },
    {
      key: "gpuDevicesText",
      label: t("GPU-PCI-Geräte"),
      placeholder: "0000:01:00.0, 0000:01:00.1",
      description: t(
        "Die Eigenschaft GPU aktiviert die automatische Erkennung, auch für NVIDIA ohne Root-Rechte. Explizite PCI-Adressen benötigen administrative VFIO-Freigabe und passende Gasttreiber.",
      ),
    },
    { key: "propertiesText", label: t("Eigenschaften (kommagetrennt)") },
    {
      key: "microVMCommand",
      label: t("Eigener MicroVM-Runner (optional)"),
      placeholder: "/opt/microvm-runner",
      description: t(
        "Leer lassen, um den integrierten QEMU/KVM-Runner zu verwenden.",
      ),
    },
    {
      key: "singleUser",
      label: t("Nur als alleiniger Benutzer"),
      type: "check",
    },
    {
      key: "containers",
      label: t("Container-Runtime freigeben"),
      type: "check",
    },
  ];
  return (
    <>
      <Title
        description={t(
          "SSH-Zugänge und Ausführungsumgebungen für deine Projekte.",
        )}
        action={
          <Button
            className="min-h-11"
            onPress={() =>
              setEditing({
                name: "",
                port: 22,
                sandbox: "auto",
                jumps: [],
                jumpHostOnly: false,
                properties: [],
                workspaceRoot: "~/.local/share/zentrale/projects",
              })
            }
          >
            <Icon name="plus" />
            {t("Maschine hinzufügen")}
          </Button>
        }
      >
        {t(personal ? "Persönliche Fernmaschinen" : "Maschinen")}
      </Title>
      <Failure message={resource.error} onRetry={resource.retry} />
      <Tabs variant="secondary" align="start" className="gap-5">
        <Tabs.ListContainer>
          <Tabs.List aria-label={t("Maschinentyp")}>
            <Tabs.Tab
              className="min-h-11 w-auto shrink-0 whitespace-nowrap"
              id={"single"}
            >
              {t("Fernmaschinen")}
              <Tabs.Indicator />
            </Tabs.Tab>
            <Tabs.Tab
              className="min-h-11 w-auto shrink-0 whitespace-nowrap"
              id={"pools"}
            >
              {"Pools"}
              <Tabs.Indicator />
            </Tabs.Tab>
          </Tabs.List>
        </Tabs.ListContainer>
        <Tabs.Panel className="p-0" id={"single"}>
          <ResourceList
            resource={resource}
            batch={machines}
            empty={t("Keine Fernmaschinen")}
            className="space-y-3"
          >
            {(machine) => (
              <MachineCard
                key={JSON.stringify(machine)}
                machine={machine}
                sandboxStatus={data?.sandboxStatuses?.find(
                  (status) => status.machineId === machine.id,
                )}
                onEdit={() =>
                  setEditing({
                    ...machine,
                    keyId: String(machine.keyId),
                    workspaceRoot:
                      machine.workspaceRoot ||
                      "~/.local/share/zentrale/projects",
                    propertiesText: machine.properties.join(", "),
                    gpuDevicesText: (machine.gpuDevices || []).join(", "),
                  })
                }
                onRemove={() => void remove("machine", machine.id)}
                removing={resource.isBusy("machine", machine.id)}
              />
            )}
          </ResourceList>
        </Tabs.Panel>
        <Tabs.Panel className="p-0" id={"pools"}>
          <div className="space-y-3">
            <Button
              className="min-h-11"
              variant="secondary"
              onPress={() => setPoolEditor({})}
            >
              {t("YAML importieren / aktualisieren")}
            </Button>
            <ResourceList
              resource={resource}
              batch={pools}
              empty={t("Keine Pools")}
              className="space-y-3"
            >
              {(pool) => (
                <PoolCard
                  key={JSON.stringify(pool)}
                  pool={pool}
                  keys={data?.sshKeys ?? []}
                  busy={resource.isBusy("pool", pool.id)}
                  onEdit={() => setPoolEditor({ id: pool.id })}
                  onRemove={() => void remove("pool", pool.id)}
                />
              )}
            </ResourceList>
          </div>
        </Tabs.Panel>
      </Tabs>
      {editing && (
        <Editor
          title={editing.id ? t("Maschine bearbeiten") : t("Neue Fernmaschine")}
          fields={(value) =>
            value.jumpHostOnly
              ? fields.filter(
                  (field) =>
                    ![
                      "workspaceRoot",
                      "sandbox",
                      "gpuDevicesText",
                      "propertiesText",
                      "microVMCommand",
                      "singleUser",
                      "containers",
                    ].includes(field.key),
                )
              : fields
          }
          steps={
            editing.id
              ? undefined
              : [
                  {
                    id: "connection",
                    title: t("Wie erreichen wir die Maschine?"),
                    description: t(
                      "Name und SSH-Adresse der Fernmaschine festlegen.",
                    ),
                    fields: ["name", "host", "port", "user"],
                  },
                  {
                    id: "access",
                    title: t("Wie meldet sich die Zentrale an?"),
                    description: t(
                      "Wähle einen SSH-Schlüssel und bei Bedarf Jump-Hosts.",
                    ),
                    fields: ["keyId", "jumps"],
                    showExtra: true,
                  },
                  {
                    id: "environment",
                    title: t("Wie sollen Agenten hier arbeiten?"),
                    fields: [
                      "jumpHostOnly",
                      "workspaceRoot",
                      "sandbox",
                      "singleUser",
                      "containers",
                    ],
                    advancedFields: [
                      "gpuDevicesText",
                      "propertiesText",
                      "microVMCommand",
                    ],
                  },
                ]
          }
          renderExtra={(value, patch, stepId) =>
            stepId === "access" && (
              <MachineAccess
                personal={personal}
                keys={data?.sshKeys ?? []}
                keyId={value.keyId}
                onChoose={(keyId) => patch({ keyId })}
              />
            )
          }
          initial={editing}
          onClose={() => setEditing(null)}
          onSave={(value) => {
            const { propertiesText, gpuDevicesText, ...input } = value;
            return api.mutate(
              "mutation($input:MachineInput!){saveMachine(input:$input){id}}",
              {
                input: {
                  ...input,
                  ...(personal ? { ownerId: user?.id } : {}),
                  keyId: Number(input.keyId),
                  gpuDevices: String(gpuDevicesText ?? "")
                    .split(",")
                    .map((s) => s.trim())
                    .filter(Boolean),
                  properties: String(propertiesText ?? "")
                    .split(",")
                    .map((s) => s.trim())
                    .filter(Boolean),
                },
              },
            );
          }}
        />
      )}
      {poolEditor && (
        <PoolEditor
          key={poolEditor.id}
          poolId={poolEditor.id}
          personal={personal}
          onClose={() => setPoolEditor(null)}
        />
      )}
    </>
  );
}

const poolTemplate = `id: rechenpool
name: Rechenpool
max_machines: 1
shared_home: false
workspace_root: /srv/zentrale/projects
single_user: true
sandbox: auto
machines:
  - id: worker-1
    name: Worker 1
    host: worker.example.org
    user: user
    properties: [GPU]
`;

function PoolEditor({
  poolId,
  personal,
  onClose,
}: {
  poolId?: string;
  personal: boolean;
  onClose: () => void;
}) {
  const { t } = useI18n();
  const api = useAPI();
  const { data, error, loading } = useQuery<{ poolConfiguration: string }>(
    "query($poolId:String!){poolConfiguration(poolId:$poolId)}",
    { poolId },
    { enabled: Boolean(poolId) },
  );
  const title = t(poolId ? "Pool bearbeiten" : "Pool-Konfiguration");
  const [template] = useState(() =>
    personal
      ? poolTemplate.replace("id: rechenpool", `id: ${newResourceId()}`)
      : poolTemplate,
  );
  const yaml = poolId ? data?.poolConfiguration : template;

  if (yaml === undefined) {
    return (
      <Inspect title={title} onClose={onClose}>
        {loading ? <Loading /> : <Failure message={error} />}
      </Inspect>
    );
  }

  return (
    <Editor
      title={title}
      className="sm:max-w-4xl"
      fields={[
        {
          key: "yaml",
          label: "YAML",
          type: "yaml",
          required: true,
          description:
            t(
              "Den Anmeldeschlüssel verwaltet die Zentrale automatisch. Hostschlüssel und CAs können unter known_hosts hinterlegt werden.",
            ) +
            " " +
            t(
              "workspace_root muss auf allen Pool-Mitgliedern dieselbe persistente Freigabe bezeichnen. Bei gemeinsamem Home ist auch ein Pfad unter ~/ möglich.",
            ),
        },
      ]}
      initial={{ yaml }}
      onClose={onClose}
      onSave={(value) =>
        api.mutate(
          "mutation($yaml:String!,$poolId:String,$personal:Boolean!){savePool(yaml:$yaml,poolId:$poolId,personal:$personal){id}}",
          { yaml: value.yaml, poolId, personal },
        )
      }
    />
  );
}
