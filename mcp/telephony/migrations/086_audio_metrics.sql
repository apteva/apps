-- The statistics page needs 15 values of each call's audio report. Reading them
-- out of the full report JSON took most of its time, so they are kept here,
-- written with the report. Reports from before this migration are filled in by
-- housekeeping; until then the statistics read those from the report itself.
CREATE TABLE telephony_audio_metrics (
 call_id TEXT PRIMARY KEY,
 telemetry INTEGER NOT NULL,
 metrics_json TEXT NOT NULL,
 coverage INTEGER NOT NULL
) WITHOUT ROWID;
-- One row per project with older reports left: they are filled newest first,
-- and the next batch starts below this report.
CREATE TABLE telephony_audio_metrics_backfill (
 project_id TEXT PRIMARY KEY,
 observed_ms INTEGER NOT NULL,
 call_id TEXT NOT NULL
);
INSERT INTO telephony_audio_metrics_backfill SELECT project_id,MAX(observed_ms)+1,'' FROM telephony_audio_reports GROUP BY project_id;
CREATE TRIGGER audio_metrics_insert AFTER INSERT ON telephony_audio_reports WHEN json_valid(NEW.summary_json) BEGIN
 INSERT INTO telephony_audio_metrics(call_id,telemetry,metrics_json,coverage)
 SELECT NEW.call_id,COALESCE(json_extract(NEW.summary_json,'$.telemetry'),0),json_array(
 COALESCE(json_extract(NEW.summary_json,'$.metrics.sip_jitter_discarded_ms'),0),
 COALESCE(json_extract(NEW.summary_json,'$.metrics.sip_concealed_ms'),0),
 COALESCE(json_extract(NEW.summary_json,'$.metrics.playback_dropped_ms'),0),
 COALESCE(json_extract(NEW.summary_json,'$.metrics.webrtc_concealed_ms'),0),
 COALESCE(json_extract(NEW.summary_json,'$.metrics.capture_dropped_ms'),0),
 COALESCE(json_extract(NEW.summary_json,'$.metrics.carrier_send_dropped_ms'),0),
 COALESCE(json_extract(NEW.summary_json,'$.metrics.sip_sequence_loss'),0),
 COALESCE(json_extract(NEW.summary_json,'$.metrics.webrtc_packets_lost'),0),
 COALESCE(json_extract(NEW.summary_json,'$.metrics.sip_read_errors'),0)+COALESCE(json_extract(NEW.summary_json,'$.metrics.sip_send_errors'),0)+COALESCE(json_extract(NEW.summary_json,'$.metrics.sip_decode_errors'),0)+COALESCE(json_extract(NEW.summary_json,'$.metrics.carrier_decode_errors'),0)+COALESCE(json_extract(NEW.summary_json,'$.metrics.sip_bye_failures'),0),
 COALESCE(json_extract(NEW.summary_json,'$.metrics.sip_pacer_sent_ms'),-1),
 COALESCE(json_extract(NEW.summary_json,'$.metrics.sip_pacer_dropped_ms'),-1),
 COALESCE(json_extract(NEW.summary_json,'$.metrics.server_webrtc_ingress_discarded_ms'),0),
 COALESCE(json_extract(NEW.summary_json,'$.metrics.playback_underrun_ms'),0)),(CASE WHEN json_type(NEW.summary_json,'$.metrics.sip_packets_received') IS NOT NULL THEN 1 ELSE 0 END
 + CASE WHEN (COALESCE(json_extract(NEW.summary_json,'$.metrics.browser_observed'),0)=1 OR COALESCE(json_extract(NEW.summary_json,'$.browser_state'),'')<>'' OR COALESCE(json_extract(NEW.summary_json,'$.context_state'),'')<>'' OR json_type(NEW.summary_json,'$.metrics.webrtc_packets_lost') IS NOT NULL) THEN 2 ELSE 0 END
 + CASE WHEN json_type(NEW.summary_json,'$.metrics.webrtc_packets_lost') IS NOT NULL THEN 4 ELSE 0 END
 + CASE WHEN (COALESCE(json_extract(NEW.summary_json,'$.metrics.browser_observed'),0)=1 OR COALESCE(json_extract(NEW.summary_json,'$.browser_state'),'')<>'' OR COALESCE(json_extract(NEW.summary_json,'$.context_state'),'')<>'' OR json_type(NEW.summary_json,'$.metrics.webrtc_packets_lost') IS NOT NULL) AND json_type(NEW.summary_json,'$.metrics.capture_dropped_ms') IS NOT NULL THEN 8 ELSE 0 END
 + CASE WHEN (COALESCE(json_extract(NEW.summary_json,'$.metrics.browser_observed'),0)=1 OR COALESCE(json_extract(NEW.summary_json,'$.browser_state'),'')<>'' OR COALESCE(json_extract(NEW.summary_json,'$.context_state'),'')<>'' OR json_type(NEW.summary_json,'$.metrics.webrtc_packets_lost') IS NOT NULL) AND json_type(NEW.summary_json,'$.metrics.server_webrtc_ingress_discarded_ms') IS NOT NULL THEN 16 ELSE 0 END
 + CASE WHEN COALESCE(json_extract(NEW.summary_json,'$.metrics.carrier_observed'),0)=1 OR json_type(NEW.summary_json,'$.metrics.sip_pacer_dropped_ms') IS NOT NULL THEN 32 ELSE 0 END
 + CASE WHEN (COALESCE(json_extract(NEW.summary_json,'$.metrics.browser_observed'),0)=1 OR COALESCE(json_extract(NEW.summary_json,'$.browser_state'),'')<>'' OR COALESCE(json_extract(NEW.summary_json,'$.context_state'),'')<>'' OR json_type(NEW.summary_json,'$.metrics.webrtc_packets_lost') IS NOT NULL) AND json_type(NEW.summary_json,'$.metrics.playback_underrun_ms') IS NOT NULL THEN 64 ELSE 0 END)
 WHERE true ON CONFLICT(call_id) DO UPDATE SET telemetry=excluded.telemetry,metrics_json=excluded.metrics_json,coverage=excluded.coverage;
END;
CREATE TRIGGER audio_metrics_update AFTER UPDATE OF summary_json ON telephony_audio_reports WHEN json_valid(NEW.summary_json) BEGIN
 INSERT INTO telephony_audio_metrics(call_id,telemetry,metrics_json,coverage)
 SELECT NEW.call_id,COALESCE(json_extract(NEW.summary_json,'$.telemetry'),0),json_array(
 COALESCE(json_extract(NEW.summary_json,'$.metrics.sip_jitter_discarded_ms'),0),
 COALESCE(json_extract(NEW.summary_json,'$.metrics.sip_concealed_ms'),0),
 COALESCE(json_extract(NEW.summary_json,'$.metrics.playback_dropped_ms'),0),
 COALESCE(json_extract(NEW.summary_json,'$.metrics.webrtc_concealed_ms'),0),
 COALESCE(json_extract(NEW.summary_json,'$.metrics.capture_dropped_ms'),0),
 COALESCE(json_extract(NEW.summary_json,'$.metrics.carrier_send_dropped_ms'),0),
 COALESCE(json_extract(NEW.summary_json,'$.metrics.sip_sequence_loss'),0),
 COALESCE(json_extract(NEW.summary_json,'$.metrics.webrtc_packets_lost'),0),
 COALESCE(json_extract(NEW.summary_json,'$.metrics.sip_read_errors'),0)+COALESCE(json_extract(NEW.summary_json,'$.metrics.sip_send_errors'),0)+COALESCE(json_extract(NEW.summary_json,'$.metrics.sip_decode_errors'),0)+COALESCE(json_extract(NEW.summary_json,'$.metrics.carrier_decode_errors'),0)+COALESCE(json_extract(NEW.summary_json,'$.metrics.sip_bye_failures'),0),
 COALESCE(json_extract(NEW.summary_json,'$.metrics.sip_pacer_sent_ms'),-1),
 COALESCE(json_extract(NEW.summary_json,'$.metrics.sip_pacer_dropped_ms'),-1),
 COALESCE(json_extract(NEW.summary_json,'$.metrics.server_webrtc_ingress_discarded_ms'),0),
 COALESCE(json_extract(NEW.summary_json,'$.metrics.playback_underrun_ms'),0)),(CASE WHEN json_type(NEW.summary_json,'$.metrics.sip_packets_received') IS NOT NULL THEN 1 ELSE 0 END
 + CASE WHEN (COALESCE(json_extract(NEW.summary_json,'$.metrics.browser_observed'),0)=1 OR COALESCE(json_extract(NEW.summary_json,'$.browser_state'),'')<>'' OR COALESCE(json_extract(NEW.summary_json,'$.context_state'),'')<>'' OR json_type(NEW.summary_json,'$.metrics.webrtc_packets_lost') IS NOT NULL) THEN 2 ELSE 0 END
 + CASE WHEN json_type(NEW.summary_json,'$.metrics.webrtc_packets_lost') IS NOT NULL THEN 4 ELSE 0 END
 + CASE WHEN (COALESCE(json_extract(NEW.summary_json,'$.metrics.browser_observed'),0)=1 OR COALESCE(json_extract(NEW.summary_json,'$.browser_state'),'')<>'' OR COALESCE(json_extract(NEW.summary_json,'$.context_state'),'')<>'' OR json_type(NEW.summary_json,'$.metrics.webrtc_packets_lost') IS NOT NULL) AND json_type(NEW.summary_json,'$.metrics.capture_dropped_ms') IS NOT NULL THEN 8 ELSE 0 END
 + CASE WHEN (COALESCE(json_extract(NEW.summary_json,'$.metrics.browser_observed'),0)=1 OR COALESCE(json_extract(NEW.summary_json,'$.browser_state'),'')<>'' OR COALESCE(json_extract(NEW.summary_json,'$.context_state'),'')<>'' OR json_type(NEW.summary_json,'$.metrics.webrtc_packets_lost') IS NOT NULL) AND json_type(NEW.summary_json,'$.metrics.server_webrtc_ingress_discarded_ms') IS NOT NULL THEN 16 ELSE 0 END
 + CASE WHEN COALESCE(json_extract(NEW.summary_json,'$.metrics.carrier_observed'),0)=1 OR json_type(NEW.summary_json,'$.metrics.sip_pacer_dropped_ms') IS NOT NULL THEN 32 ELSE 0 END
 + CASE WHEN (COALESCE(json_extract(NEW.summary_json,'$.metrics.browser_observed'),0)=1 OR COALESCE(json_extract(NEW.summary_json,'$.browser_state'),'')<>'' OR COALESCE(json_extract(NEW.summary_json,'$.context_state'),'')<>'' OR json_type(NEW.summary_json,'$.metrics.webrtc_packets_lost') IS NOT NULL) AND json_type(NEW.summary_json,'$.metrics.playback_underrun_ms') IS NOT NULL THEN 64 ELSE 0 END)
 WHERE true ON CONFLICT(call_id) DO UPDATE SET telemetry=excluded.telemetry,metrics_json=excluded.metrics_json,coverage=excluded.coverage;
END;
CREATE TRIGGER audio_metrics_delete AFTER DELETE ON telephony_audio_reports BEGIN
 DELETE FROM telephony_audio_metrics WHERE call_id=OLD.call_id;
END;
