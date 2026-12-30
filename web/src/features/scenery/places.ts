const regions: Record<string, number> = { Europe: 50, America: 38, Asia: 30, Africa: 5, Atlantic: 45, Indian: -10, Australia: -33, Pacific: -20 };

/** Places a long way from the rest of their region. */
const places: [latitude: number, cities: string][] = [
  [-50, "Coyhaique Punta_Arenas Rio_Gallegos South_Georgia Stanley Ushuaia"],
  [-30, "Asuncion Buenos_Aires Campo_Grande Catamarca Cordoba Gaborone Johannesburg Jujuy La_Rioja Maputo Maseru Mbabane Mendoza Montevideo Rosario Salta San_Juan San_Luis Santiago Sao_Paulo Tucuman Windhoek"],
  [-15, "Bahia Blantyre Cuiaba Harare La_Paz Lima Lusaka St_Helena"],
  [0, "Araguaina Belem Boa_Vista Bogota Brunei Caracas Cayenne Colombo Dili Eirunepe Fortaleza Guayaquil Guyana Jakarta Jayapura Kuala_Lumpur Kuching Maceio Makassar Manaus Noronha Panama Paramaribo Pontianak Porto_Velho Recife Rio_Branco Santarem Singapore"],
  [20, "Guam Honolulu Midway Saipan Wake"],
  [33, "Algiers Cairo Casablanca Ceuta El_Aaiun Tripoli Tunis"],
];

/** A rough latitude for a time zone, good enough to place sunrise. */
export function latitudeOf(zone: string): number | undefined {
  const names = zone.split("/"), city = names[names.length - 1];
  return places.find(([, cities]) => cities.split(" ").includes(city))?.[0] ?? regions[names[0]];
}
