import { createConversationLocalization } from "../frontend/src/i18n";
import { ProjectConversationsWidget as Widget, type ProjectConversationsWidgetProps } from "../frontend/src/AgentConversationsWidget";
import { DashboardConversations } from "./dashboard";
import { PageContextProvider } from "../frontend/src/context";

type HomeWidgetProps = ProjectConversationsWidgetProps & { widgetRows?: number };
export default function ProjectConversationsWidget(props: HomeWidgetProps) {
  if (!props.projectId) return <p>{createConversationLocalization(props).t("host.selectProject")}</p>;
  const settings = props.widgetSettings;
  const widgetSettings = {
    ...settings,
    agent_avatars: settings?.agent_avatars ?? "threads",
    show_page_context: settings?.show_page_context ?? false,
  };

  return (
    <PageContextProvider.Provider value={props.pageContext}>
      {/* Keep history out of the grid's intrinsic size. Auto rows get a readable
          minimum, while manually sized rows use exactly the space available. */}
      <div
        className="min-w-0"
        style={{ height: "100%", contain: "size", minHeight: props.widgetRows ? 0 : "clamp(460px, 65vh, 640px)" }}
      >
        <DashboardConversations
          projectId={props.projectId}
          installId={props.installId}
          locale={props.locale}
          timeZone={props.timeZone}
          messages={props.messages}
          composer={{ ...props.composer, layout: props.composer?.layout ?? settings?.composer_layout ?? "compact" }}
          agentViews={settings?.agent_views}
        >
          <div className="h-full min-h-0 min-w-0 overflow-hidden rounded-lg border border-border bg-bg">
            <Widget {...props} widgetSettings={widgetSettings} conversationsHref={props.conversationsHref ?? "/apps/conversations/page"} />
          </div>
        </DashboardConversations>
      </div>
    </PageContextProvider.Provider>
  );
}
