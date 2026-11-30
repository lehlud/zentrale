import {
  Alert,
  Button,
  Label,
  Link,
  ListBox,
  Select,
  Spinner,
} from "@heroui/react";
import { useEffect, useRef, useState } from "react";

import { useAPI, useQuery } from "./api";
import type { Config } from "./config";
import type { Agent, ModelProvider } from "./generated";
import { ModelChooser } from "./models";
import type { ModelSelection } from "./model-selection";
import { conversationHref } from "./navigation";
import { useI18n } from "./preferences";
import { useSessionUser } from "./session";
import { Empty, Failure, Inspect, Loading, useAction } from "./ui";

export function NewConversation({
  projectId,
  onClose,
}: {
  projectId: string;
  onClose: () => void;
}) {
  const { t } = useI18n();
  const api = useAPI();
  const user = useSessionUser();
  const admin = user?.role === "admin";
  const { data, error, loading } = useQuery<Pick<Config, "projects">>(`{
    projects(limit:500){id name archived readOnlyMemberIds operation { active }}
  }`);
  const [selected, setSelected] = useState(projectId);
  const [models, setModels] = useState<{
    projectId: string;
    main?: ModelSelection;
    approver?: ModelSelection;
  }>();
  const [picking, setPicking] = useState<"main" | "approver">();
  const started = useRef(false);
  const active = useRef(true);
  const action = useAction();
  const projects = (data?.projects ?? []).filter(
    (project) =>
      !project.archived &&
      !project.operation?.active &&
      !project.readOnlyMemberIds?.includes(user?.id ?? ""),
  );
  const selectedID = selected || (projects.length === 1 ? projects[0].id : "");
  const permittedID = projects.some((project) => project.id === selectedID)
    ? selectedID
    : "";
  const catalog = useQuery<
    Pick<Config, "modelDefaults"> & { modelProviders: ModelProvider[] }
  >(
    `query($projectId:String!){
      modelProviders(projectId:$projectId,includePersonal:true){id name personal}
      modelDefaults(projectId:$projectId){main{modelId} approver{modelId}}
    }`,
    { projectId: permittedID },
    { enabled: Boolean(permittedID) },
  );
  const privateProviders = (catalog.data?.modelProviders ?? []).filter(
    (provider) => provider.personal,
  );
  const selection = models?.projectId === permittedID ? models : undefined;

  useEffect(() => {
    active.current = true;
    return () => {
      active.current = false;
    };
  }, []);

  const defaults = catalog.data?.modelDefaults;
  const ready = Boolean(defaults?.main.modelId && defaults?.approver.modelId);
  const canCreate = Boolean(
    (selection?.main ?? defaults?.main)?.modelId &&
    (selection?.approver ?? defaults?.approver)?.modelId,
  );
  const create = async (id: string, choices?: typeof selection) => {
    const result = await api.mutate<{ createAgent: Agent }>(
      "mutation($projectId:String!,$name:String!,$main:ModelChoiceInput,$approver:ModelChoiceInput){createAgent(projectId:$projectId,name:$name,main:$main,approver:$approver){id}}",
      {
        projectId: id,
        name: t("Neue Unterhaltung"),
        main: choices?.main,
        approver: choices?.approver,
      },
    );
    if (!active.current) {
      return;
    }

    location.hash = conversationHref(id, result.createAgent.id) + "&compose=1";
    onClose();
  };

  useEffect(() => {
    if (
      !data ||
      !ready ||
      catalog.loading ||
      catalog.error ||
      privateProviders.length ||
      started.current
    ) {
      return;
    }

    if (!permittedID || (!projectId && projects.length !== 1)) {
      return;
    }

    started.current = true;
    setSelected(permittedID);
    void action.run(() => create(permittedID));
  }, [
    data,
    ready,
    projectId,
    permittedID,
    projects.length,
    catalog.loading,
    catalog.error,
    privateProviders.length,
  ]);

  // A selected project can open directly. Reserve the dialog for choices and
  // recovery so creating a conversation does not steal focus from its composer.
  const automatic =
    ready &&
    !catalog.error &&
    !privateProviders.length &&
    Boolean(permittedID && (projectId || projects.length === 1));
  if (!error && !action.error && (loading || automatic)) {
    return (
      <Alert
        role="status"
        className="fixed right-4 top-4 z-40 w-auto max-w-[calc(100vw-2rem)]"
      >
        <Alert.Indicator>
          <Spinner size="sm" aria-hidden="true" />
        </Alert.Indicator>
        <Alert.Content>
          <Alert.Title>{t("Unterhaltung wird erstellt …")}</Alert.Title>
        </Alert.Content>
      </Alert>
    );
  }

  return (
    <Inspect
      title={t("Neue Unterhaltung")}
      onClose={onClose}
      isBusy={action.busy}
    >
      <div className="space-y-5">
        <Failure
          message={error || catalog.error || action.error}
          onRetry={error ? () => api.refresh() : undefined}
        />
        {loading || action.busy ? (
          <Loading />
        ) : !projects.length ? (
          <Empty
            action={
              <Link href="#/projects?new=1" onPress={onClose}>
                {t("Projekt anlegen")}
              </Link>
            }
          >
            {t("Lege zuerst ein Projekt mit einer Arbeitsmaschine an.")}
          </Empty>
        ) : !ready &&
          permittedID &&
          !catalog.loading &&
          !privateProviders.length ? (
          <Empty
            action={
              <div className="flex flex-wrap justify-center gap-3">
                {admin && (
                  <Link href="#/admin-settings" onPress={onClose}>
                    {t("Standardmodelle auswählen")}
                  </Link>
                )}
                <Link href="#/providers?scope=personal" onPress={onClose}>
                  {t("Persönlichen Provider verbinden")}
                </Link>
              </div>
            }
          >
            {t("Für Hauptagent und Auto-Approver wird je ein Modell benötigt.")}
          </Empty>
        ) : (
          <form
            className="space-y-5"
            onSubmit={(event) => {
              event.preventDefault();
              if (permittedID)
                void action.run(() => create(permittedID, selection));
            }}
          >
            <p className="text-sm leading-6 text-muted">
              {t("In welchem Projekt möchtest du arbeiten?")}
            </p>
            <Select
              value={permittedID || null}
              onChange={(id) => setSelected(String(id ?? ""))}
              className="gap-2"
              isRequired
            >
              <Label>{t("Projekt")}</Label>
              <Select.Trigger className="min-h-11">
                <Select.Value />
                <Select.Indicator />
              </Select.Trigger>
              <Select.Popover>
                <ListBox>
                  {projects.map((project) => (
                    <ListBox.Item
                      id={project.id}
                      key={project.id}
                      textValue={project.name}
                    >
                      <Label>{project.name}</Label>
                      <ListBox.ItemIndicator />
                    </ListBox.Item>
                  ))}
                </ListBox>
              </Select.Popover>
            </Select>
            {privateProviders.length > 0 && (
              <div className="flex flex-wrap gap-2">
                {(["main", "approver"] as const).map((role) => (
                  <Button
                    key={role}
                    type="button"
                    variant="secondary"
                    onPress={() => setPicking(role)}
                  >
                    {t(role === "main" ? "Hauptagent" : "Auto-Approver")}:{" "}
                    {selection?.[role]?.modelId ||
                      defaults?.[role]?.modelId ||
                      t("Standard")}
                  </Button>
                ))}
              </div>
            )}
            <div className="flex justify-end">
              <Button
                type="submit"
                isDisabled={!permittedID || catalog.loading || !canCreate}
                className="min-h-11"
              >
                {t("Unterhaltung starten")}
              </Button>
            </div>
          </form>
        )}
      </div>
      {picking && privateProviders.length > 0 && (
        <ModelChooser
          title={t(picking === "main" ? "Hauptagent" : "Auto-Approver")}
          providers={privateProviders}
          projectId={permittedID}
          role={picking}
          value={
            selection?.[picking] ?? {
              providerId: "",
              modelId: "",
              reasoningLevel: "",
            }
          }
          onChange={(choice) =>
            setModels({
              ...selection,
              projectId: permittedID,
              [picking]: choice,
            })
          }
          onClose={() => setPicking(undefined)}
        />
      )}
    </Inspect>
  );
}
