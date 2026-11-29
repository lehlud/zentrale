import { Button, Card } from "@heroui/react";
import { useState } from "react";

import { useAPI, useQuery } from "./api";
import type {
  PolicyHandoverSettings as SavedPolicyHandover,
  PolicyHandoverSettingsInput,
  Provider,
} from "./generated";
import { ModelChoiceForm } from "./models";
import { useI18n } from "./preferences";
import { Failure, Inspect, useAction } from "./ui";

const settingsQuery = `query {
  policyHandoverSettings {
    model { providerId modelId reasoningLevel }
  }
  providers(limit:500) { id name kind connected modelCount }
}`;

type ModelProvider = Pick<Provider, "id" | "name"> &
  Pick<Provider, "connected" | "modelCount">;

const emptyChoice = { providerId: "", modelId: "", reasoningLevel: "" };

export function PolicyHandoverSettings() {
  const { t } = useI18n();
  const api = useAPI();
  const { data, error } = useQuery<{
    policyHandoverSettings?: SavedPolicyHandover | null;
    providers: ModelProvider[];
  }>(settingsQuery);
  const action = useAction();
  const [choosing, setChoosing] = useState(false);
  const settings = data?.policyHandoverSettings;
  const providers = (data?.providers ?? []).filter(
    (provider) => provider.connected && provider.modelCount > 0,
  );
  const model = settings?.model;
  const providerName = providers.find(
    (provider) => provider.id === model?.providerId,
  )?.name;

  const save = async (input: PolicyHandoverSettingsInput) => {
    await api.mutate(
      "mutation($input:PolicyHandoverSettingsInput!){setPolicyHandover(input:$input)}",
      { input },
    );
    setChoosing(false);
  };

  return (
    <section aria-labelledby="policy-handover-title" className="min-w-0">
      <div className="mb-5 max-w-2xl space-y-1.5">
        <h2 id="policy-handover-title" className="text-base font-medium">
          {t("Wiederanlauf nach Anbieterablehnung")}
        </h2>
        <p className="text-sm leading-6 text-muted">
          {t(
            "Lehnt ein Anbieter eine Anfrage unter seiner Cyber-Policy ab, verdichtet dieses Modell den Verlauf für einen neuen Anlauf. Ohne Auswahl schreibt das Auto-Approver-Modell der Unterhaltung die Übergabe. Geprüft wird die neue Anfrage weiterhin vom ursprünglichen Anbieter.",
          )}
        </p>
      </div>
      <Failure message={error || action.error} />
      <Card variant="secondary">
        <Card.Content className="flex flex-wrap items-center justify-between gap-3 py-4">
          <p className="min-w-0 break-all text-sm">
            {model?.modelId
              ? `${providerName || model.providerId} · ${model.modelId}`
              : t("Auto-Approver-Modell der Unterhaltung")}
          </p>
          <div className="flex flex-wrap gap-2">
            <Button
              size="sm"
              variant="secondary"
              className="min-h-11"
              isDisabled={!providers.length || action.busy}
              onPress={() => setChoosing(true)}
            >
              {t("Modell auswählen")}
            </Button>
            {model?.modelId && (
              <Button
                size="sm"
                variant="ghost"
                className="min-h-11"
                isPending={action.busy}
                onPress={() =>
                  action.run(() => save({ model: emptyChoice }), "reset")
                }
              >
                {t("Auf Auto-Approver zurücksetzen")}
              </Button>
            )}
          </div>
        </Card.Content>
      </Card>
      {choosing && (
        <Inspect
          title={t("Modell für den Wiederanlauf auswählen")}
          onClose={() => setChoosing(false)}
          placement="top"
        >
          <ModelChoiceForm
            role="policy_handover"
            providers={providers}
            value={model ?? emptyChoice}
            onApply={(choice) => save({ model: choice })}
          />
        </Inspect>
      )}
    </section>
  );
}
