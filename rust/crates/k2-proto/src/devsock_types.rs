use serde::{Deserialize, Serialize};

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct DeviceInfo {
    pub mac: String,
    pub model: String,
    pub sn: String,
    pub version: String,
    #[serde(rename = "videoPort")]
    pub video_port: u16,
    #[serde(rename = "wssPort")]
    pub wss_port: u16,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ModifyMaterialMsg {
    #[serde(rename = "boxId")]
    pub box_id: Option<i32>,
    #[serde(rename = "boxType", default)]
    pub box_type: i32,
    pub id: Option<i32>,
    #[serde(default)]
    pub rfid: String,
    #[serde(rename = "type", default)]
    pub material_type: String,
    #[serde(default)]
    pub color: String,
}

pub fn parse_modify_material(msg: &ModifyMaterialMsg) -> Result<(i32, char, String, String), String> {
    let mut box_id = msg.box_id.ok_or_else(|| "modifyMaterial: boxId missing".to_string())?;
    if msg.box_type == 1 {
        box_id = 0;
    }
    let slot = if box_id > 0 {
        let id = msg.id.ok_or_else(|| "modifyMaterial: id must be 0..3".to_string())?;
        if !(0..=3).contains(&id) {
            return Err("modifyMaterial: id must be 0..3".to_string());
        }
        b"ABCD"[id as usize] as char
    } else {
        'A'
    };
    let rfid = msg.rfid.trim();
    let mut material = msg.material_type.trim().to_string();
    if rfid.len() == 5 && rfid.bytes().all(|b| b.is_ascii_digit()) {
        material = format!("0{rfid}");
    } else if rfid.len() == 6 && rfid.bytes().all(|b| b.is_ascii_digit()) {
        material = rfid.to_string();
    }
    let color = msg.color.trim().to_string();
    if material.is_empty() && color.is_empty() {
        return Err("modifyMaterial: clearing a bay is not supported".to_string());
    }
    Ok((box_id, slot, material, color))
}
