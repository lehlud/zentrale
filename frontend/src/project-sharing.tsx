import { Button, Input, Label, TextField } from "@heroui/react";
import { useState } from "react";

import { useAPI, useQuery } from "./api";
import type { Project } from "./generated";
import { useI18n } from "./preferences";
import { Failure, Inspect, useAction } from "./ui";

type ProjectDialog = { project: Project; onClose: () => void };

export function ProjectAccess({ project, onClose }: ProjectDialog) {
  const { t } = useI18n();
  const api = useAPI();
  const action = useAction();
  const [username, setUsername] = useState("");
  const [readOnly, setReadOnly] = useState(false);
  const { data, error } = useQuery<{
    projectMembers: { username: string; name: string; readOnly: boolean }[];
  }>(
    "query($id:String!){projectMembers(projectId:$id){username name readOnly}}",
    {
      id: project.id,
    },
  );

  const change = (name: string, add: boolean, viewOnly = false) =>
    action.run(async () => {
      await api.mutate(
        "mutation($id:String!,$username:String!,$add:Boolean!,$readOnly:Boolean!){setProjectMember(projectId:$id,username:$username,add:$add,readOnly:$readOnly)}",
        { id: project.id, username: name.trim(), add, readOnly: viewOnly },
      );
      if (add && name === username) setUsername("");
    });

  return (
    <Inspect
      title={t("Mitglieder · {name}", { name: project.name })}
      onClose={onClose}
    >
      <div className="space-y-4">
        <Failure message={error || action.error} />
        <p className="text-sm text-muted">
          {t(
            "Mit Schreibzugriff können Mitglieder im Projekt arbeiten. Mit Lesezugriff können sie Unterhaltungen und Fortschritt live mitverfolgen.",
          )}
        </p>
        <form
          className="flex flex-wrap items-end gap-2"
          onSubmit={(event) => {
            event.preventDefault();
            void change(username, true, readOnly);
          }}
        >
          <TextField
            className="min-w-0 flex-1"
            value={username}
            onChange={setUsername}
          >
            <Label>{t("Benutzername")}</Label>
            <Input autoComplete="off" />
          </TextField>
          <label className="grid gap-1 text-sm">
            {t("Zugriff")}
            <select
              className="min-h-11 rounded-md border border-border bg-surface px-2"
              value={readOnly ? "read" : "write"}
              onChange={(event) => setReadOnly(event.target.value === "read")}
            >
              <option value="write">{t("Schreiben")}</option>
              <option value="read">{t("Nur lesen")}</option>
            </select>
          </label>
          <Button
            type="submit"
            isDisabled={!username.trim()}
            isPending={action.busy}
          >
            {t("Hinzufügen")}
          </Button>
        </form>
        <ul className="divide-y divide-separator">
          {data?.projectMembers.map((member) => (
            <li
              key={member.username}
              className="flex items-center justify-between gap-2 py-2"
            >
              <span className="min-w-0 truncate">
                {member.name || member.username}{" "}
                <small className="text-muted">@{member.username}</small>
              </span>
              <select
                className="min-h-9 rounded-md border border-border bg-surface px-2 text-sm"
                aria-label={t("Zugriff für {name}", { name: member.username })}
                value={member.readOnly ? "read" : "write"}
                disabled={action.busy}
                onChange={(event) =>
                  void change(
                    member.username,
                    true,
                    event.target.value === "read",
                  )
                }
              >
                <option value="write">{t("Schreiben")}</option>
                <option value="read">{t("Nur lesen")}</option>
              </select>
              <Button
                size="sm"
                variant="ghost"
                isDisabled={action.busy}
                onPress={() => change(member.username, false)}
              >
                {t("Entfernen")}
              </Button>
            </li>
          ))}
        </ul>
      </div>
    </Inspect>
  );
}

export function ProjectArchive({ project, onClose }: ProjectDialog) {
  const { t } = useI18n();
  const api = useAPI();
  const action = useAction();

  return (
    <Inspect
      title={t("{name} archivieren", { name: project.name })}
      onClose={onClose}
    >
      <div className="space-y-4">
        <p className="text-sm text-muted">
          {t(
            "Unterhaltungen bleiben lesbar. Wenn alle Git-Arbeitskopien sauber sind, werden VMs und Projektdaten auf den Fernmaschinen entfernt.",
          )}
        </p>
        <p className="text-sm text-muted">
          {t("Laufende Unterhaltungen und Jobs werden gestoppt.")}
        </p>
        <Failure message={action.error} />
        <Button
          variant="danger"
          isPending={action.busy}
          onPress={() =>
            action.run(async () => {
              await api.mutate(
                "mutation($id:String!){archiveProject(projectId:$id)}",
                { id: project.id },
              );
              onClose();
            })
          }
        >
          {t(project.archivePending ? "Aufräumen wiederholen" : "Archivieren")}
        </Button>
      </div>
    </Inspect>
  );
}
