import { Button, Link, ProgressBar } from "@heroui/react";
import type { ReactNode } from "react";

import { useAPI } from "./api";
import type { ProjectOperation } from "./generated";
import { useI18n } from "./preferences";
import { Failure, useAction } from "./ui";

export const projectOperationFields =
  "operation { id kind phase active error machineId poolId }";

const operations: Record<
  string,
  { title: string; phases: [string, string][] }
> = {
  archive: {
    title: "Projekt wird archiviert",
    phases: [
      ["stopping", "Laufende Unterhaltungen und Jobs werden gestoppt."],
      ["verifying", "Git-Arbeitskopien und Projektspeicher werden geprüft."],
      ["cleanup", "Fernmaschinen werden bereinigt."],
    ],
  },
  move: {
    title: "Projekt wird umgezogen",
    phases: [
      ["stopping", "Laufende Unterhaltungen und Jobs werden gestoppt."],
      ["copying", "Projektdaten werden übertragen …"],
      ["cleanup", "Altes Setup wird bereinigt …"],
    ],
  },
  delete: {
    title: "Projekt wird gelöscht",
    phases: [
      ["stopping", "Laufende Unterhaltungen und Jobs werden gestoppt."],
      ["cleanup", "Unterhaltungen und Projektdaten werden entfernt."],
    ],
  },
  reset: {
    title: "Projekt-VMs werden zurückgesetzt",
    phases: [
      ["stopping", "Laufende Unterhaltungen und Jobs werden gestoppt."],
      ["resetting", "Zentrale setzt die VMs des Projekts zurück."],
    ],
  },
};

export function ProjectOperationBoundary({
  projectId,
  operation,
  owner,
  children,
}: {
  projectId: string;
  operation: ProjectOperation | null | undefined;
  owner?: boolean;
  children: ReactNode;
}) {
  const { t } = useI18n();
  const api = useAPI();
  const action = useAction();
  const active = Boolean(operation?.active);
  const current = operations[operation?.kind ?? ""];
  const phases = current?.phases ?? [];
  const phase = phases.findIndex(([id]) => id === operation?.phase);
  const title = t(current?.title ?? "Projektvorgang läuft");
  const step = phase >= 0 ? phase : undefined;
  const progress =
    step === undefined
      ? undefined
      : t("Schritt {current} von {total}", {
          current: step + 1,
          total: phases.length,
        });

  return (
    <section className={active ? "relative isolate min-h-[80dvh]" : undefined}>
      {!active && <Failure message={operation?.error && t(operation.error)} />}
      <div
        inert={active || undefined}
        className={
          active ? "pointer-events-none opacity-40 grayscale" : undefined
        }
      >
        {children}
      </div>
      {operation?.active && (
        <div className="absolute inset-0 z-30 bg-background/55">
          <div className="sticky top-0 grid min-h-[75dvh] items-center justify-items-center px-4 py-8">
            <div className="w-full max-w-md space-y-4 rounded-2xl border border-border bg-surface p-6 shadow-lg">
              <div role="status" className="space-y-2">
                <h2 className="text-lg font-semibold">{title}</h2>
                {step !== undefined && (
                  <p className="text-sm text-muted">{t(phases[step][1])}</p>
                )}
              </div>
              <ProgressBar
                aria-label={title}
                value={step}
                maxValue={Math.max(1, phases.length)}
                valueLabel={progress}
                isIndeterminate={step === undefined}
              >
                <ProgressBar.Track>
                  <ProgressBar.Fill />
                </ProgressBar.Track>
              </ProgressBar>
              {progress && <p className="text-xs text-muted">{progress}</p>}
              <Failure
                message={
                  action.error || (operation.error && t(operation.error))
                }
              />
              {owner && operation.kind === "move" && operation.error && (
                <Button
                  isPending={action.busy}
                  onPress={() =>
                    action.run(() =>
                      api.mutate(
                        "mutation($projectId:String!,$machineId:String,$poolId:String){moveProject(projectId:$projectId,machineId:$machineId,poolId:$poolId)}",
                        {
                          projectId,
                          machineId: operation.machineId,
                          poolId: operation.poolId,
                        },
                        { announce: false },
                      ),
                    )
                  }
                >
                  {t("Umzug fortsetzen")}
                </Button>
              )}
              <Link href="#/projects">{t("Zur Projektübersicht")}</Link>
            </div>
          </div>
        </div>
      )}
    </section>
  );
}
