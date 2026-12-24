// Shapes returned by the PCB Studio HTTP API, plus the small request helpers.

export interface Artifact { id:number; kind:string; format:string; name:string; size_bytes:number; storage_file_id?:string; storage_status?:string }
export interface Check { code:string; severity:"error"|"warning"|"info"; message:string; object_ids?:string[] }
export interface Validation { status:string; errors:number; warnings:number; report:{ checks:Check[] } }
export interface Revision { id:number; number:number; source_sha256:string; definition:Definition; parent_id?:number; note?:string; author?:string; created_at?:string; validation_status?:string }
export interface Design { id:number; name:string; status:string; current_revision_id:number; archived?:boolean; current_revision?:Revision; validation?:Validation; artifacts?:Artifact[]; updated_at:string }
export interface Point { x_nm:number; y_nm:number }
export interface MechanicalSpec { schema:string;datum:{origin:string;handedness:string;x_axis:string;y_axis:string;z_axis:string};tolerances?:{xy_nm:number;z_nm:number;panel_opening_fit_nm:number;fastener_fit_nm:number};mounting_holes:{id:string;x_nm:number;y_nm:number;diameter_nm:number;plated:boolean;fastener?:string;head_clearance_nm?:number;position_tolerance_nm?:number;diameter_tolerance_nm?:number}[];component_envelopes:{id:string;component_id?:string;kind?:string;shape?:string;model_ref?:string;label?:string;x_nm:number;y_nm:number;z_min_nm:number;z_max_nm:number;width_nm:number;depth_nm:number;rotation_udeg?:number;tolerance_nm?:number}[];panel_openings:{id:string;component_id?:string;kind?:string;face:string;x_nm:number;y_nm:number;z_nm:number;width_nm:number;height_nm:number;radius_nm?:number;depth_nm?:number;tolerance_nm?:number}[];clearance_zones:{id:string;owner_id?:string;kind:string;x_nm:number;y_nm:number;z_min_nm:number;z_max_nm:number;width_nm:number;depth_nm:number;rotation_udeg?:number}[] }
export interface MechanicalValidation { status:string;errors:number;warnings:number;checks:Check[];metrics:Record<string,number> }
export interface Pad { id:string;pin_id:string;shape:"rect"|"roundrect"|"circle"|"oval";x_nm:number;y_nm:number;width_nm:number;height_nm:number;drill_nm?:number;layers:string[] }
export interface Definition {
  schema:string; name?:string;
  board:{ width_nm:number; height_nm:number; thickness_nm?:number; corner_radius_nm?:number; outline?:Point[]; cutouts?:{id:string;kind:string;x_nm:number;y_nm:number;width_nm?:number;height_nm?:number;diameter_nm?:number;rotation_udeg?:number;polygon?:Point[]}[]; layers:{id:string;kind:string;order:number}[] };
  rules:{ min_clearance_nm:number; min_trace_width_nm:number; min_edge_clearance_nm:number;min_drill_nm?:number;min_annular_ring_nm?:number };
  components:{ id:string;designator:string;name:string;value?:string;mpn?:string;footprint?:string;position:{x_nm:number;y_nm:number;rotation_udeg:number;side:string};body?:{width_nm:number;height_nm:number;offset_x_nm?:number;offset_y_nm?:number};pins?:{id:string;number?:string;name?:string}[];pads?:Pad[] }[];
  nets:{id:string;name:string;nodes?:{component_id:string;pin_id:string}[]}[];
  traces:{id:string;net_id:string;layer:string;width_nm:number;points:Point[]}[];
  vias:{id:string;net_id:string;x_nm:number;y_nm:number;diameter_nm:number;drill_nm:number;from_layer:string;to_layer:string}[];
  zones?:{id:string;net_id:string;layer:string;clearance_nm?:number;polygon:Point[]}[];
  keepouts?:{id:string;kind:string;layer?:string;owner_id?:string;polygon:Point[]}[];
  differential_pairs?:{id:string;positive_net_id:string;negative_net_id:string;target_ohms?:number;gap_nm:number;gap_tolerance_nm?:number;max_skew_nm:number}[];
  net_classes?:{id:string;net_ids:string[];trace_width_nm?:number;clearance_nm?:number;via_diameter_nm?:number;via_drill_nm?:number;priority?:number}[];
  simulation?:unknown;
  template?:boolean;
  derived_from?:{design_id:number;revision_id:number;include:string[]};
  wiring?:WiringSpec;
  mechanical?:MechanicalSpec;
}
export interface RoutePlan { status:string;grid_nm:number;routed_nets:string[];skipped_nets?:string[];failures?:{net_id:string;message:string}[];operations:{type:string;trace?:Definition["traces"][number];via?:Definition["vias"][number]}[];metrics:{requested_nets:number;routed_nets:number;skipped_nets:number;trace_count:number;via_count:number;total_length_nm:number;visited_nodes:number} }
export interface SimulationResult { status:string;duration_us:number;step_us:number;samples:number;final_voltage_v:Record<string,number>;final_digital:Record<string,string>;waveforms:{probe_id:string;net_id:string;kind:string;unit:string;points:{time_us:number;value:number;digital?:string}[]}[];device_states?:Record<string,unknown>[];warnings?:string[] }
export interface FirmwareResult { status:string;runtime:string;board:string;duration_us:number;serial_baud?:number;serial_output:string[];pin_states:Record<string,string>;i2c_transactions:{time_us:number;address:number;bytes:number[];status:string}[];warnings?:string[] }
export interface WiringSpec { schema:string;canvas:{width:number;height:number;grid?:number};parts:{id:string;library_id:string;label?:string;x:number;y:number;rotation_deg?:number;properties?:Record<string,unknown>}[];wires:{id:string;net_id:string;color?:string;from:{part_id:string;pin_id:string};to:{part_id:string;pin_id:string};points?:{x:number;y:number}[]}[];annotations?:{id:string;text:string;x:number;y:number}[];steps?:{id:string;title:string;instruction:string;part_ids?:string[];wire_ids?:string[]}[];firmware?:{board:string;source:string;pin_map?:Record<string,string>} }
export interface WiringSimulation { status:string;warnings?:string[];board:string;firmware:FirmwareResult;part_states:Record<string,{active?:boolean;brightness?:number;color?:string}> }
export interface FabricationVerification { status:string;errors:number;checks:Check[];files:{path:string;kind:string;bytes:number;apertures?:number;draws?:number;regions?:number;drill_tools?:number;holes?:number}[];summary:Record<string,number> }
export interface ProductionReadiness { status:string;errors:number;warnings:number;checks:Check[];metrics:Record<string,number>;physical_validation:string;next_action:string }

export interface SchematicView { present:boolean;revision_id:number;sheets:{id:string;title?:string;size:string}[];erc:{status:string;errors:number;warnings:number;checks:Check[]};schematic?:{symbols?:unknown[]}|null }
export interface BringUpCheck { id:string;title:string;kind:string;net_id?:string;test_point?:string;expected_min?:number;expected_max?:number;unit?:string;required:boolean;instruction:string }
export interface BringUpStatus { status:string;checks:BringUpCheck[];boards:{board_serial:string;status:string;passed:number;failed:number;missing_check_ids:string[];latest:Record<string,string>}[] }
export interface Order { id:number;revision_id:number;fabricator:string;quantity:number;assembly:boolean;status:string;external_order_id?:string;quote_amount?:number;quote_currency?:string;tracking?:string;note?:string;created_at?:string }
export interface Sourcing { provider:string;currency?:string;build_quantity:number;parts:{mpn:string;designators?:string[];status?:string;stock?:number;unit_price?:number}[];missing_mpn_designators:string[];order_total?:number;short_parts:number;unpriced_parts:number }
export interface ReleaseOverview { revision_id:number;revision_number:number;readiness:ProductionReadiness&{firmware?:{status:string;detail?:string};sourcing?:{status:string;detail?:string}};bring_up:BringUpStatus;sourcing:Sourcing|null;orders:Order[];release_artifact:Artifact|null;package_contents:string[];fab_profile:{id:string;name:string;fabricator:string;reference:boolean}|null;placements:number;fab_upload_pages:Record<string,string> }
export interface LCSCMatchRow { designators:string[];query:string;current_lcsc?:string;match?:{lcsc:string;mpn:string;package:string;stock:number;basic:boolean};exact_mpn:boolean;basis?:string;status:string;unit_usd?:number;error?:string }
export interface LCSCMatchResult { revision_id:number;build_quantity:number;matches:LCSCMatchRow[];parts_total_usd:number;unpriced_lines:number;applied?:number }
export interface TemplateItem { design_id:number;name:string;revision_number:number;board_mm:number[];fixed_components:number }

/** One typed edit, as accepted by pcb_operations_apply. */
export interface Operation { type:string; [field:string]:unknown }
export interface LibraryPart { id:string;name:string;category:string;description?:string;mpn?:string;lcsc?:string;footprint:string;pad_count:number;pin_count:number }

const API="/api/apps/pcb/api";
export function url(path:string,projectId:string){return `${API}${path}${path.includes("?")?"&":"?"}project_id=${encodeURIComponent(projectId)}`}
export async function request(path:string,projectId:string,init?:RequestInit){const response=await fetch(url(path,projectId),{credentials:"same-origin",...init,headers:{"Content-Type":"application/json",...(init?.headers||{})}});const body=await response.json().catch(()=>({}));if(!response.ok)throw new Error(body.error||response.statusText);return body}
export const post=(path:string,projectId:string,body:unknown={})=>request(path,projectId,{method:"POST",body:JSON.stringify(body)});
export const mm=(nm:number)=>nm/1e6;
export const DEFAULT_FIRMWARE=`#include <Wire.h>

void setup() {
  Serial.begin(115200);
  Wire.begin();
  Wire.beginTransmission(0x70);
  Wire.write(0x7C);
  Wire.endTransmission();
  pinMode(8, OUTPUT);
}

void loop() {
  float temperature = sensor.readTemperature();
  float humidity = sensor.readHumidity();
  Serial.print("Temperature: ");
  Serial.println(temperature);
  Serial.print("Humidity: ");
  Serial.println(humidity);
  digitalWrite(8, HIGH);
  delay(1000);
}`;
