import { Link, Tabs } from "@heroui/react";
import { useState, type ReactNode } from "react";

import { ActionsMenu, type MenuAction } from "./actions-menu";
import { useAPI, useQuery } from "./api";
import { ChatModelSelect, chatModelFields } from "./chat-model-select";
import type { ModelChoice, ModelProvider } from "./generated";
import { PresetSelect } from "./model-presets";
import type { ModelSelection, ModelSelections } from "./model-selection";
import { ModelChooser, ModelChoiceForm } from "./models";
import { useI18n } from "./preferences";
import { Failure, Inspect, Loading, useAction } from "./ui";

const projectModelQuery = `query($agentId:String!,$projectId:String!) {
  conversationModels(agentId:$agentId) {
    main { providerId modelId reasoningLevel }
    approver { providerId modelId reasoningLevel }
  }
  conversationModelPresets(agentId:$agentId) { providerId modelId reasoningLevel }
  modelProviders(projectId:$projectId,includePersonal:true) { id name personal }
}`;

const chatModelQuery = `query($agentId:String!) {
  conversationModels(agentId:$agentId) { main { ${chatModelFields} } }
  conversationModelPresets(agentId:$agentId) { ${chatModelFields} }
  modelProviders(includePersonal:true) { id name personal }
}`;

type ChatModelData = {
  conversationModels: { main: ModelChoice };
  conversationModelPresets: ModelChoice[] | null;
  modelProviders: ModelProvider[];
};

const changeModel =
  "mutation($agentId:String!,$role:String!,$choice:ModelChoiceInput!){setConversationModel(agentId:$agentId,role:$role,choice:$choice)}";

export function ShortChatControls({
  agentId,
  title,
  editableModel,
  actions,
  menuDisabled,
  branchSwitcher,
}: {
  agentId: string;
  title: string;
  editableModel: boolean;
  actions: MenuAction[];
  menuDisabled: boolean;
  branchSwitcher: ReactNode;
}) {
  const { t } = useI18n();
  const api = useAPI();
  const action = useAction();
  const [personal, setPersonal] = useState(false);
  const { data, error } = useQuery<ChatModelData>(
    chatModelQuery,
    { agentId },
    { enabled: editableModel },
  );
  const value = editableModel ? data?.conversationModels?.main : undefined;
  const presets = [...(data?.conversationModelPresets ?? [])];
  if (
    value?.modelId &&
    !presets.some(
      (choice) =>
        choice.providerId === value.providerId &&
        choice.modelId === value.modelId &&
        choice.reasoningLevel === value.reasoningLevel,
    )
  ) {
    presets.unshift(value);
  }
  const privateProviders = (data?.modelProviders ?? []).filter(
    (provider) => provider.personal,
  );
  const change = (choice: ModelSelection) =>
    action.run(() =>
      api.mutate(changeModel, { agentId, role: "main", choice }),
    );
  const menuActions = [...actions];
  if (value && privateProviders.length > 0) {
    menuActions.unshift({
      id: "personal-model",
      label: t("Persönliches Modell"),
      isDisabled: action.busy,
      onAction: () => setPersonal(true),
    });
  }

  return (
    <>
      {value && (
        <div className="min-w-0 max-w-[65%]">
          <ChatModelSelect
            value={value}
            presets={presets}
            disabled={action.busy}
            onChange={change}
          />
        </div>
      )}
      <h1 className="min-w-0 flex-1 truncate text-lg font-medium">{title}</h1>
      {branchSwitcher}
      {menuActions.length > 0 && (
        <ActionsMenu
          label={t("Unterhaltungsaktionen")}
          actions={menuActions}
          isDisabled={menuDisabled}
        />
      )}
      {personal && value && privateProviders.length > 0 && (
        <ModelChooser
          title={t("Persönliches Modell")}
          providers={privateProviders}
          value={value}
          onChange={change}
          onClose={() => setPersonal(false)}
        />
      )}
      {editableModel && <Failure message={error || action.error} />}
    </>
  );
}

export function ConversationModelDialog({
  agentId,
  projectId = "",
  shortChat = false,
  onClose,
}: {
  agentId: string;
  projectId?: string;
  shortChat?: boolean;
  onClose: () => void;
}) {
  const { t } = useI18n();
  const api = useAPI();
  const action = useAction();
  const { data, error, loading } = useQuery<{
    conversationModels: ModelSelections;
    conversationModelPresets?: ModelSelection[] | null;
    modelProviders: ModelProvider[];
  }>(projectModelQuery, { agentId, projectId });
  const roles = ["main", "approver"] as const;
  const providers = data?.modelProviders ?? [];
  const privateProviders = providers.filter((provider) => provider.personal);

  function picker(role: (typeof roles)[number]) {
    if (!data) return null;

    const choice = data.conversationModels[role];
    const presets = data.conversationModelPresets;
    const selectModel = async (choice: ModelSelection) => {
      await api.mutate(changeModel, { agentId, role, choice });
    };

    if (presets) {
      return (
        <>
          {presets.length ? (
            <PresetSelect
              label={t("Modell")}
              placeholder={t("Modell auswählen")}
              value={choice}
              presets={presets}
              providers={providers}
              disabled={action.busy}
              allowEmpty={false}
              onChange={(choice) => action.run(() => selectModel(choice))}
            />
          ) : (
            <p className="text-sm text-muted">
              {t("Keine Modelle freigegeben.")}
            </p>
          )}
          {privateProviders.length > 0 && (
            <details className="space-y-3">
              <summary className="cursor-pointer text-sm">
                {t("Persönliches Modell")}
              </summary>
              <ModelChoiceForm
                providers={privateProviders}
                value={choice}
                role={role}
                projectId={projectId}
                onApply={selectModel}
              />
            </details>
          )}
        </>
      );
    }

    return (
      <ModelChoiceForm
        providers={providers}
        role={role}
        value={choice}
        projectId={projectId}
        onApply={selectModel}
      />
    );
  }

  return (
    <Inspect
      title={t("Modelle der Unterhaltung")}
      onClose={onClose}
      placement="top"
    >
      <Failure
        message={error || action.error}
        onRetry={error ? () => api.refresh() : undefined}
      />
      {loading && <Loading />}
      {data &&
        (data.conversationModelPresets || providers.length ? (
          shortChat ? (
            picker("main")
          ) : (
            <Tabs variant="secondary" align="start" className="gap-4">
              <Tabs.ListContainer>
                <Tabs.List aria-label={t("Modelle der Unterhaltung")}>
                  {roles.map((role) => (
                    <Tabs.Tab key={role} id={role} className="min-h-11">
                      {t(role === "main" ? "Hauptagent" : "Auto-Approver")}
                      <Tabs.Indicator />
                    </Tabs.Tab>
                  ))}
                </Tabs.List>
              </Tabs.ListContainer>
              {roles.map((role) => (
                <Tabs.Panel key={role} id={role} className="space-y-4 p-0">
                  {picker(role)}
                </Tabs.Panel>
              ))}
            </Tabs>
          )
        ) : (
          <p className="text-sm text-muted">
            {t("Zuerst einen Provider verbinden und seine Modelle laden.")}{" "}
            <Link href="#/providers" onPress={onClose}>
              {t("Provider konfigurieren")}
            </Link>
          </p>
        ))}
    </Inspect>
  );
}
