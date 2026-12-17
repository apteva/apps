import {createRoot} from "react-dom/client";
import DashboardChat from "../../ui/AgentConversationsWidget.mjs";
import DashboardProject from "../../ui/ProjectConversationsWidget.mjs";
import DashboardPanel from "../../ui/ConversationsPanel.mjs";
import DashboardInbox from "../../ui/InboxWidget.mjs";
const config=(window as any).APP_CARD_TEST;
const query=new URLSearchParams(location.search);
const surface=query.get("surface")??"widget";
// ?agent_views=on|off sets the widget's choice; ?rail=1 gives the panel a host widget column.
const agentViews=query.get("agent_views")??undefined;
const Rail=({children}:{children:any})=><div data-test-rail="" style={{height:"100%",overflow:"auto"}}><p>Host widget column</p>{children}</div>;
const props={projectId:config.projectId,installId:config.installId,appName:"conversations",instanceId:config.agentId,widgetContext:(window as any).APP_CARD_WIDGET_CONTEXT};
createRoot(document.getElementById("root")!).render(<main style={{height:"100vh",padding:16,boxSizing:"border-box"}}>
  {surface==="panel"?<DashboardPanel {...props} workspaceRail={query.get("rail")?Rail:undefined}/>:surface==="project"?<DashboardProject {...props}/>:surface==="inbox"||surface==="global-inbox"?<DashboardInbox {...props} dashboardScope={surface==="global-inbox"?"global":"project"}/>:<DashboardChat {...props} widgetSettings={{display_mode:"single",show_new_conversation:false,agent_views:agentViews}}/>}
</main>);
