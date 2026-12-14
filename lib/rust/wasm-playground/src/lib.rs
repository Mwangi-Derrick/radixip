use std::net::IpAddr;
use std::str::FromStr;

use ipnetwork::IpNetwork;
use radixip::tree::CompressedTree;
use radixip::{Metadata, NodeVariant, RadixEngine, StandardEngine};
use serde_json::json;
use wasm_bindgen::prelude::*;

/// Browser-friendly façade over the same compressed RadixIP trie used by the Rust engine.
#[wasm_bindgen]
pub struct PlaygroundEngine {
    inner: StandardEngine<CompressedTree>,
}

#[wasm_bindgen]
impl PlaygroundEngine {
    #[wasm_bindgen(constructor)]
    pub fn new() -> Self {
        Self {
            inner: StandardEngine::new(CompressedTree::new(NodeVariant::NormalRadixNode)),
        }
    }

    /// Insert or replace an exact CIDR prefix and its decision label.
    pub fn insert(&self, cidr: &str, decision: &str) -> Result<(), JsValue> {
        let prefix = IpNetwork::from_str(cidr)
            .map_err(|error| JsValue::from_str(&format!("Invalid CIDR: {error}")))?;
        let mut metadata = Metadata::new(decision);
        metadata
            .attributes
            .insert("prefix".to_owned(), prefix.to_string());
        self.inner
            .insert(prefix, metadata)
            .map_err(|error| JsValue::from_str(&error))
    }

    /// Remove an exact CIDR rule. Returns true when the prefix existed.
    pub fn remove(&self, cidr: &str) -> Result<bool, JsValue> {
        let prefix = IpNetwork::from_str(cidr)
            .map_err(|error| JsValue::from_str(&format!("Invalid CIDR: {error}")))?;
        Ok(self.inner.remove(&prefix).is_some())
    }

    /// Clear every rule currently loaded into this playground instance.
    pub fn clear(&self) {
        self.inner.clear();
    }

    /// Return the number of loaded prefixes.
    pub fn size(&self) -> usize {
        self.inner.size()
    }

    /// Run an IPv4 or IPv6 longest-prefix match and return its matched rule as JSON.
    pub fn lookup(&self, address: &str) -> Result<String, JsValue> {
        let ip = IpAddr::from_str(address)
            .map_err(|error| JsValue::from_str(&format!("Invalid IP address: {error}")))?;
        let result = match self.inner.lookup(&ip) {
            Some(metadata) => json!({
                "address": ip.to_string(),
                "matched": metadata.attributes.get("prefix"),
                "decision": metadata.value,
            }),
            None => json!({
                "address": ip.to_string(),
                "matched": null,
                "decision": null,
            }),
        };
        serde_json::to_string(&result).map_err(|error| JsValue::from_str(&error.to_string()))
    }
}

impl Default for PlaygroundEngine {
    fn default() -> Self {
        Self::new()
    }
}
