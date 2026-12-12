import {createRoot} from "react-dom/client";
import RecordingPlayer from "../../ui/RecordingPlayer";
const mp3 = location.search.includes("mp3=1");
createRoot(document.getElementById("root")!).render(<RecordingPlayer recording={{storage_format:mp3?"mp3":"wav",playback_source:mp3?"storage":"local",playback_urls:{mix:"/audio/mix",caller:"/audio/caller",agent:"/audio/agent",original:mp3?"/audio/mp3":"/audio/original"}}}/>);
