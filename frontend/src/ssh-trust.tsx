import { Alert, Button } from "@heroui/react";

import { useAPI } from "./api";
import type { SSHHostKey } from "./generated";
import { useI18n } from "./preferences";
import { useSessionUser } from "./session";
import { Failure, useAction } from "./ui";

export function HostKeyTrust({
  challenge,
  onTrusted,
}: {
  challenge: SSHHostKey;
  onTrusted: () => Promise<void>;
}) {
  const api = useAPI();
  const { t } = useI18n();
  const user = useSessionUser();
  const action = useAction();
  const personal = Boolean(challenge.ownerId);
  const canTrust = !personal || user?.id === challenge.ownerId;

  return (
    <Alert status="warning" className="min-w-0">
      <Alert.Indicator />
      <Alert.Content className="min-w-0 space-y-3">
        <Alert.Title>
          {challenge.repositorySourceId
            ? t("Git-Host-Schlüssel prüfen")
            : t("Host-Schlüssel prüfen")}
        </Alert.Title>
        <p className="text-sm">
          {challenge.previousFingerprint
            ? t(
                "Der Git-Host bietet einen anderen Schlüssel an. Vergleiche den Fingerprint mit einer vertrauenswürdigen Quelle, bevor du ihn bestätigst.",
              )
            : t(
                "Diesem Host-Schlüssel wird noch nicht vertraut. Den Fingerprint vor dem Verbinden prüfen.",
              )}
        </p>
        <dl className="space-y-2 text-sm">
          <div>
            <dt className="font-medium">Host</dt>
            <dd className="break-all">{challenge.host}</dd>
          </div>
          {challenge.previousFingerprint && (
            <div>
              <dt className="font-medium">{t("Bisheriger Fingerprint")}</dt>
              <dd className="break-all font-mono text-xs">
                {challenge.previousFingerprint}
              </dd>
            </div>
          )}
          <div>
            <dt className="font-medium">Fingerprint</dt>
            <dd className="break-all font-mono text-xs">
              {challenge.fingerprint}
            </dd>
          </div>
        </dl>
        <details>
          <summary className="min-h-6 cursor-pointer text-sm">
            {t("Öffentlichen Schlüssel anzeigen")}
          </summary>
          <code className="mt-2 block break-all text-xs">
            {challenge.publicKey}
          </code>
        </details>
        <Failure message={action.error} />
        {canTrust ? (
          <Button
            className="h-auto min-h-11 max-w-full whitespace-normal py-3"
            variant="secondary"
            isPending={action.busy}
            onPress={() =>
              action.run(async () => {
                if (challenge.repositorySourceId) {
                  await api.mutate(
                    "mutation($sourceId:String!,$host:String!,$publicKey:String!,$previousFingerprint:String!){trustRepositoryHostKey(sourceId:$sourceId,host:$host,publicKey:$publicKey,previousFingerprint:$previousFingerprint)}",
                    {
                      sourceId: challenge.repositorySourceId,
                      host: challenge.host,
                      publicKey: challenge.publicKey,
                      previousFingerprint: challenge.previousFingerprint,
                    },
                  );
                } else {
                  await api.mutate(
                    "mutation($publicKey:String!,$trust:String!,$personal:Boolean!){trustHostKey(publicKey:$publicKey,trust:$trust,personal:$personal)}",
                    {
                      publicKey: challenge.publicKey,
                      trust: "trust",
                      personal,
                    },
                  );
                }
                await onTrusted();
              })
            }
          >
            {t("Schlüssel vertrauen und erneut verbinden")}
          </Button>
        ) : (
          <p className="text-sm">
            {t(
              "Der Eigentümer der Fernmaschine muss den Host-Schlüssel bestätigen.",
            )}
          </p>
        )}
      </Alert.Content>
    </Alert>
  );
}
