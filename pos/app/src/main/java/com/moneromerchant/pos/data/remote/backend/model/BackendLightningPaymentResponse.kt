package com.moneromerchant.pos.data.remote.backend.model

import kotlinx.serialization.Serializable

@Serializable
data class BackendLightningPaymentResponse(
    val transaction_id: Int,
    val trade_id: String,
    val status: String,
    val provider_name: String? = null,
    val provider_id: String? = null,
    val ticker_from: String,
    val network_from: String,
    val ticker_to: String,
    val network_to: String,
    val amount_from: String? = null,
    val amount_to: String? = null,
    val invoice: String,
    val invoice_memo: String? = null,
    val payout_address: String,
    val refund_address: String? = null,
    val accepted: Boolean,
    val confirmed: Boolean,
    val monero_subaddress: String,
    val payment_instructions: String,
)
