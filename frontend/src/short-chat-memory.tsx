import { Button, Chip, Label, Switch } from "@heroui/react";
import { useState } from "react";

import { useAPI, useQuery } from "./api";
import type { ShortChatMemory, ShortChatMemoryEntry } from "./generated";
import { useI18n } from "./preferences";
import { Editor, Failure, Inspect, Loading, useAction } from "./ui";

const memoryFields = "enabled revision entries { id text pending updatedAt }";

type EntryDraft = {
  entry?: ShortChatMemoryEntry;
  revision: number;
};

export function ShortChatMemorySettings() {
  const { t } = useI18n();
  const api = useAPI();
  const { data, error, loading } = useQuery<{
    shortChatMemory: ShortChatMemory;
  }>(`{shortChatMemory {${memoryFields}}}`);
  const [draft, setDraft] = useState<EntryDraft>();
  const [deleting, setDeleting] = useState<EntryDraft>();
  const action = useAction();
  const memory = data?.shortChatMemory;

  const update = (
    operation: string,
    revision: number,
    id?: string,
    text?: string,
  ) =>
    api.mutate(
      `mutation($revision:Int!,$action:String!,$id:String,$text:String) {
        updateShortChatMemory(revision:$revision,action:$action,id:$id,text:$text) { revision }
      }`,
      { revision, action: operation, id, text },
      { announce: false },
    );

  return (
    <section
      aria-labelledby="short-chat-memory-title"
      className="space-y-3 border-t border-separator pt-6"
    >
      <h2 id="short-chat-memory-title" className="text-base font-medium">
        {t("Erinnerungen für Kurzchats")}
      </h2>
      <p className="text-sm text-muted">
        {t(
          "Kurzchats können sich dauerhaft gemeinte Präferenzen merken und Lernvorschläge machen. Gespeicherte Erinnerungen werden bei aktiver Funktion an das gewählte Chatmodell gesendet.",
        )}
      </p>
      <Failure message={error || (!deleting && action.error) || ""} />
      {loading && !memory && <Loading />}
      {memory && (
        <>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <Switch
              isSelected={memory.enabled}
              isDisabled={action.busy}
              onChange={(enabled) =>
                action.run(() =>
                  update(enabled ? "enable" : "disable", memory.revision),
                )
              }
            >
              <Switch.Content className="min-h-11">
                <Switch.Control>
                  <Switch.Thumb />
                </Switch.Control>
                <Label>{t("Erinnerungen verwenden")}</Label>
              </Switch.Content>
            </Switch>
            <Button
              variant="secondary"
              isDisabled={action.busy}
              onPress={() => setDraft({ revision: memory.revision })}
            >
              {t("Erinnerung hinzufügen")}
            </Button>
          </div>
          {memory.entries?.length ? (
            <ul className="divide-y divide-separator rounded-lg border border-separator px-3">
              {[...memory.entries].reverse().map((entry) => (
                <li key={entry.id} className="space-y-2 py-3">
                  {entry.pending && <Chip size="sm">{t("Lernvorschlag")}</Chip>}
                  <p className="whitespace-pre-wrap break-words text-sm">
                    {entry.text}
                  </p>
                  <div className="flex flex-wrap gap-1">
                    {entry.pending && (
                      <Button
                        size="sm"
                        variant="secondary"
                        isDisabled={action.busy}
                        onPress={() =>
                          action.run(() =>
                            update(
                              "save",
                              memory.revision,
                              entry.id,
                              entry.text,
                            ),
                          )
                        }
                      >
                        {t("Übernehmen")}
                      </Button>
                    )}
                    <Button
                      size="sm"
                      variant="ghost"
                      isDisabled={action.busy}
                      onPress={() =>
                        setDraft({ entry, revision: memory.revision })
                      }
                    >
                      {t("Bearbeiten")}
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      isDisabled={action.busy}
                      onPress={() => {
                        action.clearError();
                        setDeleting({ entry, revision: memory.revision });
                      }}
                    >
                      {t("Löschen")}
                    </Button>
                  </div>
                </li>
              ))}
            </ul>
          ) : (
            <p className="text-sm text-muted">
              {t("Noch keine Erinnerungen.")}
            </p>
          )}
        </>
      )}
      {draft && (
        <Editor
          title={t(
            draft.entry ? "Erinnerung bearbeiten" : "Erinnerung hinzufügen",
          )}
          initial={{ text: draft.entry?.text ?? "" }}
          fields={[
            {
              key: "text",
              label: t("Erinnerung"),
              type: "textarea",
              required: true,
            },
          ]}
          onClose={() => setDraft(undefined)}
          onSave={({ text }) =>
            update("save", draft.revision, draft.entry?.id, String(text ?? ""))
          }
        />
      )}
      {deleting?.entry && (
        <Inspect
          title={t("Erinnerung löschen")}
          isBusy={action.busy}
          onClose={() => {
            setDeleting(undefined);
            action.clearError();
          }}
        >
          <p className="whitespace-pre-wrap break-words text-sm">
            {deleting.entry.text}
          </p>
          <Failure message={action.error} />
          <div className="mt-4 flex justify-end gap-2">
            <Button
              variant="ghost"
              isDisabled={action.busy}
              onPress={() => setDeleting(undefined)}
            >
              {t("Abbrechen")}
            </Button>
            <Button
              variant="danger"
              isPending={action.busy}
              onPress={() =>
                action.run(async () => {
                  await update("delete", deleting.revision, deleting.entry?.id);
                  setDeleting(undefined);
                })
              }
            >
              {t("Löschen")}
            </Button>
          </div>
        </Inspect>
      )}
    </section>
  );
}
