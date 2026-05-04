package com.moneromerchant.pos.data.remote.backend.model

import kotlinx.serialization.Serializable

@Serializable
data class BackendCreateLightningPaymentRequest(
    val amount_from: String = "",
    val refund_address: String = "",
    val provider: String = "",
    val webhook_key: String = "",
)
