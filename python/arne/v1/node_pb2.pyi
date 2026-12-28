from google.protobuf import empty_pb2 as _empty_pb2
from google.protobuf import struct_pb2 as _struct_pb2
from google.protobuf.internal import containers as _containers
from google.protobuf import descriptor as _descriptor
from google.protobuf import message as _message
from collections.abc import Iterable as _Iterable, Mapping as _Mapping
from typing import ClassVar as _ClassVar, Optional as _Optional, Union as _Union

DESCRIPTOR: _descriptor.FileDescriptor

class Account(_message.Message):
    __slots__ = ("address", "auth", "balances", "exists", "nonce")
    class BalancesEntry(_message.Message):
        __slots__ = ("key", "value")
        KEY_FIELD_NUMBER: _ClassVar[int]
        VALUE_FIELD_NUMBER: _ClassVar[int]
        key: str
        value: int
        def __init__(self, key: _Optional[str] = ..., value: _Optional[int] = ...) -> None: ...
    ADDRESS_FIELD_NUMBER: _ClassVar[int]
    AUTH_FIELD_NUMBER: _ClassVar[int]
    BALANCES_FIELD_NUMBER: _ClassVar[int]
    EXISTS_FIELD_NUMBER: _ClassVar[int]
    NONCE_FIELD_NUMBER: _ClassVar[int]
    address: str
    auth: str
    balances: _containers.ScalarMap[str, int]
    exists: bool
    nonce: int
    def __init__(self, address: _Optional[str] = ..., auth: _Optional[str] = ..., balances: _Optional[_Mapping[str, int]] = ..., exists: _Optional[bool] = ..., nonce: _Optional[int] = ...) -> None: ...

class AccountTx(_message.Message):
    __slots__ = ("code", "error", "events", "fee", "fee_asset", "hash", "height", "index", "signer", "success", "time")
    CODE_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    EVENTS_FIELD_NUMBER: _ClassVar[int]
    FEE_FIELD_NUMBER: _ClassVar[int]
    FEE_ASSET_FIELD_NUMBER: _ClassVar[int]
    HASH_FIELD_NUMBER: _ClassVar[int]
    HEIGHT_FIELD_NUMBER: _ClassVar[int]
    INDEX_FIELD_NUMBER: _ClassVar[int]
    SIGNER_FIELD_NUMBER: _ClassVar[int]
    SUCCESS_FIELD_NUMBER: _ClassVar[int]
    TIME_FIELD_NUMBER: _ClassVar[int]
    code: str
    error: str
    events: _containers.RepeatedCompositeFieldContainer[ReceiptEvent]
    fee: int
    fee_asset: str
    hash: str
    height: int
    index: int
    signer: str
    success: bool
    time: int
    def __init__(self, code: _Optional[str] = ..., error: _Optional[str] = ..., events: _Optional[_Iterable[_Union[ReceiptEvent, _Mapping]]] = ..., fee: _Optional[int] = ..., fee_asset: _Optional[str] = ..., hash: _Optional[str] = ..., height: _Optional[int] = ..., index: _Optional[int] = ..., signer: _Optional[str] = ..., success: _Optional[bool] = ..., time: _Optional[int] = ...) -> None: ...

class AccountTxPage(_message.Message):
    __slots__ = ("items", "next_cursor")
    ITEMS_FIELD_NUMBER: _ClassVar[int]
    NEXT_CURSOR_FIELD_NUMBER: _ClassVar[int]
    items: _containers.RepeatedCompositeFieldContainer[AccountTx]
    next_cursor: str
    def __init__(self, items: _Optional[_Iterable[_Union[AccountTx, _Mapping]]] = ..., next_cursor: _Optional[str] = ...) -> None: ...

class Asset(_message.Message):
    __slots__ = ("burned", "decimals", "id", "issuer", "max_supply", "metadata", "name", "policy", "registered", "supply", "symbol")
    class MetadataEntry(_message.Message):
        __slots__ = ("key", "value")
        KEY_FIELD_NUMBER: _ClassVar[int]
        VALUE_FIELD_NUMBER: _ClassVar[int]
        key: str
        value: str
        def __init__(self, key: _Optional[str] = ..., value: _Optional[str] = ...) -> None: ...
    BURNED_FIELD_NUMBER: _ClassVar[int]
    CLASS_FIELD_NUMBER: _ClassVar[int]
    DECIMALS_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    ISSUER_FIELD_NUMBER: _ClassVar[int]
    MAX_SUPPLY_FIELD_NUMBER: _ClassVar[int]
    METADATA_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    POLICY_FIELD_NUMBER: _ClassVar[int]
    REGISTERED_FIELD_NUMBER: _ClassVar[int]
    SUPPLY_FIELD_NUMBER: _ClassVar[int]
    SYMBOL_FIELD_NUMBER: _ClassVar[int]
    burned: int
    decimals: int
    id: str
    issuer: str
    max_supply: int
    metadata: _containers.ScalarMap[str, str]
    name: str
    policy: str
    registered: int
    supply: int
    symbol: str
    def __init__(self, burned: _Optional[int] = ..., decimals: _Optional[int] = ..., id: _Optional[str] = ..., issuer: _Optional[str] = ..., max_supply: _Optional[int] = ..., metadata: _Optional[_Mapping[str, str]] = ..., name: _Optional[str] = ..., policy: _Optional[str] = ..., registered: _Optional[int] = ..., supply: _Optional[int] = ..., symbol: _Optional[str] = ..., **kwargs) -> None: ...

class AssetPage(_message.Message):
    __slots__ = ("items", "next_cursor")
    ITEMS_FIELD_NUMBER: _ClassVar[int]
    NEXT_CURSOR_FIELD_NUMBER: _ClassVar[int]
    items: _containers.RepeatedCompositeFieldContainer[Asset]
    next_cursor: str
    def __init__(self, items: _Optional[_Iterable[_Union[Asset, _Mapping]]] = ..., next_cursor: _Optional[str] = ...) -> None: ...

class AuditGrant(_message.Message):
    __slots__ = ("assets", "auditor", "id", "purpose", "until")
    ASSETS_FIELD_NUMBER: _ClassVar[int]
    AUDITOR_FIELD_NUMBER: _ClassVar[int]
    FROM_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    PURPOSE_FIELD_NUMBER: _ClassVar[int]
    UNTIL_FIELD_NUMBER: _ClassVar[int]
    assets: _containers.RepeatedScalarFieldContainer[str]
    auditor: str
    id: str
    purpose: str
    until: int
    def __init__(self, assets: _Optional[_Iterable[str]] = ..., auditor: _Optional[str] = ..., id: _Optional[str] = ..., purpose: _Optional[str] = ..., until: _Optional[int] = ..., **kwargs) -> None: ...

class AuditGrantEvent(_message.Message):
    __slots__ = ("action", "asset", "auditor", "grant", "purpose", "result", "seq", "time")
    ACTION_FIELD_NUMBER: _ClassVar[int]
    ASSET_FIELD_NUMBER: _ClassVar[int]
    AUDITOR_FIELD_NUMBER: _ClassVar[int]
    GRANT_FIELD_NUMBER: _ClassVar[int]
    PURPOSE_FIELD_NUMBER: _ClassVar[int]
    RESULT_FIELD_NUMBER: _ClassVar[int]
    SEQ_FIELD_NUMBER: _ClassVar[int]
    TIME_FIELD_NUMBER: _ClassVar[int]
    action: str
    asset: str
    auditor: str
    grant: str
    purpose: str
    result: str
    seq: int
    time: int
    def __init__(self, action: _Optional[str] = ..., asset: _Optional[str] = ..., auditor: _Optional[str] = ..., grant: _Optional[str] = ..., purpose: _Optional[str] = ..., result: _Optional[str] = ..., seq: _Optional[int] = ..., time: _Optional[int] = ...) -> None: ...

class AuditGrantEventPage(_message.Message):
    __slots__ = ("items",)
    ITEMS_FIELD_NUMBER: _ClassVar[int]
    items: _containers.RepeatedCompositeFieldContainer[AuditGrantEvent]
    def __init__(self, items: _Optional[_Iterable[_Union[AuditGrantEvent, _Mapping]]] = ...) -> None: ...

class AuditGrantPage(_message.Message):
    __slots__ = ("items",)
    ITEMS_FIELD_NUMBER: _ClassVar[int]
    items: _containers.RepeatedCompositeFieldContainer[AuditGrant]
    def __init__(self, items: _Optional[_Iterable[_Union[AuditGrant, _Mapping]]] = ...) -> None: ...

class Block(_message.Message):
    __slots__ = ("cursor", "hash", "height", "prev_root", "proposer", "state_root", "time", "tx_hashes", "tx_root")
    CURSOR_FIELD_NUMBER: _ClassVar[int]
    HASH_FIELD_NUMBER: _ClassVar[int]
    HEIGHT_FIELD_NUMBER: _ClassVar[int]
    PREV_ROOT_FIELD_NUMBER: _ClassVar[int]
    PROPOSER_FIELD_NUMBER: _ClassVar[int]
    STATE_ROOT_FIELD_NUMBER: _ClassVar[int]
    TIME_FIELD_NUMBER: _ClassVar[int]
    TX_HASHES_FIELD_NUMBER: _ClassVar[int]
    TX_ROOT_FIELD_NUMBER: _ClassVar[int]
    cursor: int
    hash: str
    height: int
    prev_root: str
    proposer: str
    state_root: str
    time: int
    tx_hashes: _containers.RepeatedScalarFieldContainer[str]
    tx_root: str
    def __init__(self, cursor: _Optional[int] = ..., hash: _Optional[str] = ..., height: _Optional[int] = ..., prev_root: _Optional[str] = ..., proposer: _Optional[str] = ..., state_root: _Optional[str] = ..., time: _Optional[int] = ..., tx_hashes: _Optional[_Iterable[str]] = ..., tx_root: _Optional[str] = ...) -> None: ...

class BlockPage(_message.Message):
    __slots__ = ("items", "next_cursor")
    ITEMS_FIELD_NUMBER: _ClassVar[int]
    NEXT_CURSOR_FIELD_NUMBER: _ClassVar[int]
    items: _containers.RepeatedCompositeFieldContainer[Block]
    next_cursor: int
    def __init__(self, items: _Optional[_Iterable[_Union[Block, _Mapping]]] = ..., next_cursor: _Optional[int] = ...) -> None: ...

class ChannelFile(_message.Message):
    __slots__ = ("hash", "name", "pointer", "size")
    HASH_FIELD_NUMBER: _ClassVar[int]
    NAME_FIELD_NUMBER: _ClassVar[int]
    POINTER_FIELD_NUMBER: _ClassVar[int]
    SIZE_FIELD_NUMBER: _ClassVar[int]
    hash: str
    name: str
    pointer: str
    size: int
    def __init__(self, hash: _Optional[str] = ..., name: _Optional[str] = ..., pointer: _Optional[str] = ..., size: _Optional[int] = ...) -> None: ...

class ChannelGroup(_message.Message):
    __slots__ = ("epoch", "group", "members", "v", "wrapped")
    class WrappedEntry(_message.Message):
        __slots__ = ("key", "value")
        KEY_FIELD_NUMBER: _ClassVar[int]
        VALUE_FIELD_NUMBER: _ClassVar[int]
        key: str
        value: str
        def __init__(self, key: _Optional[str] = ..., value: _Optional[str] = ...) -> None: ...
    EPOCH_FIELD_NUMBER: _ClassVar[int]
    GROUP_FIELD_NUMBER: _ClassVar[int]
    MEMBERS_FIELD_NUMBER: _ClassVar[int]
    V_FIELD_NUMBER: _ClassVar[int]
    WRAPPED_FIELD_NUMBER: _ClassVar[int]
    epoch: int
    group: str
    members: _containers.RepeatedCompositeFieldContainer[ChannelGroupMember]
    v: int
    wrapped: _containers.ScalarMap[str, str]
    def __init__(self, epoch: _Optional[int] = ..., group: _Optional[str] = ..., members: _Optional[_Iterable[_Union[ChannelGroupMember, _Mapping]]] = ..., v: _Optional[int] = ..., wrapped: _Optional[_Mapping[str, str]] = ...) -> None: ...

class ChannelGroupCommit(_message.Message):
    __slots__ = ("commit",)
    COMMIT_FIELD_NUMBER: _ClassVar[int]
    commit: ChannelGroupCommitBody
    def __init__(self, commit: _Optional[_Union[ChannelGroupCommitBody, _Mapping]] = ...) -> None: ...

class ChannelGroupCommitBody(_message.Message):
    __slots__ = ("action", "base_epoch", "epoch", "group", "identity", "members", "sig", "signer", "v", "wrapped")
    class WrappedEntry(_message.Message):
        __slots__ = ("key", "value")
        KEY_FIELD_NUMBER: _ClassVar[int]
        VALUE_FIELD_NUMBER: _ClassVar[int]
        key: str
        value: str
        def __init__(self, key: _Optional[str] = ..., value: _Optional[str] = ...) -> None: ...
    ACTION_FIELD_NUMBER: _ClassVar[int]
    BASE_EPOCH_FIELD_NUMBER: _ClassVar[int]
    EPOCH_FIELD_NUMBER: _ClassVar[int]
    GROUP_FIELD_NUMBER: _ClassVar[int]
    IDENTITY_FIELD_NUMBER: _ClassVar[int]
    MEMBERS_FIELD_NUMBER: _ClassVar[int]
    SIG_FIELD_NUMBER: _ClassVar[int]
    SIGNER_FIELD_NUMBER: _ClassVar[int]
    V_FIELD_NUMBER: _ClassVar[int]
    WRAPPED_FIELD_NUMBER: _ClassVar[int]
    action: str
    base_epoch: int
    epoch: int
    group: str
    identity: str
    members: _containers.RepeatedCompositeFieldContainer[ChannelGroupMember]
    sig: str
    signer: str
    v: int
    wrapped: _containers.ScalarMap[str, str]
    def __init__(self, action: _Optional[str] = ..., base_epoch: _Optional[int] = ..., epoch: _Optional[int] = ..., group: _Optional[str] = ..., identity: _Optional[str] = ..., members: _Optional[_Iterable[_Union[ChannelGroupMember, _Mapping]]] = ..., sig: _Optional[str] = ..., signer: _Optional[str] = ..., v: _Optional[int] = ..., wrapped: _Optional[_Mapping[str, str]] = ...) -> None: ...

class ChannelGroupMember(_message.Message):
    __slots__ = ("id", "identity", "key")
    ID_FIELD_NUMBER: _ClassVar[int]
    IDENTITY_FIELD_NUMBER: _ClassVar[int]
    KEY_FIELD_NUMBER: _ClassVar[int]
    id: str
    identity: str
    key: str
    def __init__(self, id: _Optional[str] = ..., identity: _Optional[str] = ..., key: _Optional[str] = ...) -> None: ...

class ChannelMessage(_message.Message):
    __slots__ = ("channel", "ciphertext", "client_id", "file", "id", "kind", "notice", "payment", "sender", "seq", "system", "text", "time")
    CHANNEL_FIELD_NUMBER: _ClassVar[int]
    CIPHERTEXT_FIELD_NUMBER: _ClassVar[int]
    CLIENT_ID_FIELD_NUMBER: _ClassVar[int]
    FILE_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    NOTICE_FIELD_NUMBER: _ClassVar[int]
    PAYMENT_FIELD_NUMBER: _ClassVar[int]
    SENDER_FIELD_NUMBER: _ClassVar[int]
    SEQ_FIELD_NUMBER: _ClassVar[int]
    SYSTEM_FIELD_NUMBER: _ClassVar[int]
    TEXT_FIELD_NUMBER: _ClassVar[int]
    TIME_FIELD_NUMBER: _ClassVar[int]
    channel: str
    ciphertext: str
    client_id: str
    file: ChannelFile
    id: str
    kind: str
    notice: str
    payment: str
    sender: str
    seq: int
    system: bool
    text: str
    time: int
    def __init__(self, channel: _Optional[str] = ..., ciphertext: _Optional[str] = ..., client_id: _Optional[str] = ..., file: _Optional[_Union[ChannelFile, _Mapping]] = ..., id: _Optional[str] = ..., kind: _Optional[str] = ..., notice: _Optional[str] = ..., payment: _Optional[str] = ..., sender: _Optional[str] = ..., seq: _Optional[int] = ..., system: _Optional[bool] = ..., text: _Optional[str] = ..., time: _Optional[int] = ...) -> None: ...

class ChannelMessagePage(_message.Message):
    __slots__ = ("items", "next_cursor")
    ITEMS_FIELD_NUMBER: _ClassVar[int]
    NEXT_CURSOR_FIELD_NUMBER: _ClassVar[int]
    items: _containers.RepeatedCompositeFieldContainer[ChannelMessage]
    next_cursor: int
    def __init__(self, items: _Optional[_Iterable[_Union[ChannelMessage, _Mapping]]] = ..., next_cursor: _Optional[int] = ...) -> None: ...

class ChannelMessageRequest(_message.Message):
    __slots__ = ("ciphertext", "client_id", "file", "kind", "notice", "payment", "sender", "text")
    CIPHERTEXT_FIELD_NUMBER: _ClassVar[int]
    CLIENT_ID_FIELD_NUMBER: _ClassVar[int]
    FILE_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    NOTICE_FIELD_NUMBER: _ClassVar[int]
    PAYMENT_FIELD_NUMBER: _ClassVar[int]
    SENDER_FIELD_NUMBER: _ClassVar[int]
    TEXT_FIELD_NUMBER: _ClassVar[int]
    ciphertext: str
    client_id: str
    file: ChannelFile
    kind: str
    notice: str
    payment: str
    sender: str
    text: str
    def __init__(self, ciphertext: _Optional[str] = ..., client_id: _Optional[str] = ..., file: _Optional[_Union[ChannelFile, _Mapping]] = ..., kind: _Optional[str] = ..., notice: _Optional[str] = ..., payment: _Optional[str] = ..., sender: _Optional[str] = ..., text: _Optional[str] = ...) -> None: ...

class ChannelPublishResult(_message.Message):
    __slots__ = ("duplicate", "message")
    DUPLICATE_FIELD_NUMBER: _ClassVar[int]
    MESSAGE_FIELD_NUMBER: _ClassVar[int]
    duplicate: bool
    message: ChannelMessage
    def __init__(self, duplicate: _Optional[bool] = ..., message: _Optional[_Union[ChannelMessage, _Mapping]] = ...) -> None: ...

class Circuit(_message.Message):
    __slots__ = ("activated_at", "deprecated_at", "digest", "version")
    ACTIVATED_AT_FIELD_NUMBER: _ClassVar[int]
    DEPRECATED_AT_FIELD_NUMBER: _ClassVar[int]
    DIGEST_FIELD_NUMBER: _ClassVar[int]
    VERSION_FIELD_NUMBER: _ClassVar[int]
    activated_at: int
    deprecated_at: int
    digest: str
    version: int
    def __init__(self, activated_at: _Optional[int] = ..., deprecated_at: _Optional[int] = ..., digest: _Optional[str] = ..., version: _Optional[int] = ...) -> None: ...

class CommitChannelGroupRequest(_message.Message):
    __slots__ = ("body", "channel")
    BODY_FIELD_NUMBER: _ClassVar[int]
    CHANNEL_FIELD_NUMBER: _ClassVar[int]
    body: ChannelGroupCommit
    channel: str
    def __init__(self, body: _Optional[_Union[ChannelGroupCommit, _Mapping]] = ..., channel: _Optional[str] = ...) -> None: ...

class CreateAuditGrantRequest(_message.Message):
    __slots__ = ("body",)
    BODY_FIELD_NUMBER: _ClassVar[int]
    body: GrantRequest
    def __init__(self, body: _Optional[_Union[GrantRequest, _Mapping]] = ...) -> None: ...

class CreateChannelGroupRequest(_message.Message):
    __slots__ = ("body", "channel")
    BODY_FIELD_NUMBER: _ClassVar[int]
    CHANNEL_FIELD_NUMBER: _ClassVar[int]
    body: ChannelGroup
    channel: str
    def __init__(self, body: _Optional[_Union[ChannelGroup, _Mapping]] = ..., channel: _Optional[str] = ...) -> None: ...

class Error(_message.Message):
    __slots__ = ("error",)
    class Error(_message.Message):
        __slots__ = ("code", "message", "block_time", "chain")
        CODE_FIELD_NUMBER: _ClassVar[int]
        MESSAGE_FIELD_NUMBER: _ClassVar[int]
        BLOCK_TIME_FIELD_NUMBER: _ClassVar[int]
        CHAIN_FIELD_NUMBER: _ClassVar[int]
        code: str
        message: str
        block_time: int
        chain: str
        def __init__(self, code: _Optional[str] = ..., message: _Optional[str] = ..., block_time: _Optional[int] = ..., chain: _Optional[str] = ...) -> None: ...
    ERROR_FIELD_NUMBER: _ClassVar[int]
    error: Error.Error
    def __init__(self, error: _Optional[_Union[Error.Error, _Mapping]] = ...) -> None: ...

class Escrow(_message.Message):
    __slots__ = ("amount", "arbiter", "asset", "beneficiary", "created_at", "id", "payer", "status", "timeout")
    AMOUNT_FIELD_NUMBER: _ClassVar[int]
    ARBITER_FIELD_NUMBER: _ClassVar[int]
    ASSET_FIELD_NUMBER: _ClassVar[int]
    BENEFICIARY_FIELD_NUMBER: _ClassVar[int]
    CREATED_AT_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    PAYER_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    TIMEOUT_FIELD_NUMBER: _ClassVar[int]
    amount: int
    arbiter: str
    asset: str
    beneficiary: str
    created_at: int
    id: str
    payer: str
    status: str
    timeout: int
    def __init__(self, amount: _Optional[int] = ..., arbiter: _Optional[str] = ..., asset: _Optional[str] = ..., beneficiary: _Optional[str] = ..., created_at: _Optional[int] = ..., id: _Optional[str] = ..., payer: _Optional[str] = ..., status: _Optional[str] = ..., timeout: _Optional[int] = ...) -> None: ...

class EventData(_message.Message):
    __slots__ = ("channel", "earliest", "hash", "height", "index", "message", "proposer", "receipt", "stream", "time", "tx_hashes", "type")
    CHANNEL_FIELD_NUMBER: _ClassVar[int]
    EARLIEST_FIELD_NUMBER: _ClassVar[int]
    HASH_FIELD_NUMBER: _ClassVar[int]
    HEIGHT_FIELD_NUMBER: _ClassVar[int]
    INDEX_FIELD_NUMBER: _ClassVar[int]
    MESSAGE_FIELD_NUMBER: _ClassVar[int]
    PROPOSER_FIELD_NUMBER: _ClassVar[int]
    RECEIPT_FIELD_NUMBER: _ClassVar[int]
    STREAM_FIELD_NUMBER: _ClassVar[int]
    TIME_FIELD_NUMBER: _ClassVar[int]
    TX_HASHES_FIELD_NUMBER: _ClassVar[int]
    TYPE_FIELD_NUMBER: _ClassVar[int]
    channel: str
    earliest: str
    hash: str
    height: int
    index: int
    message: ChannelMessage
    proposer: str
    receipt: Receipt
    stream: str
    time: int
    tx_hashes: _containers.RepeatedScalarFieldContainer[str]
    type: str
    def __init__(self, channel: _Optional[str] = ..., earliest: _Optional[str] = ..., hash: _Optional[str] = ..., height: _Optional[int] = ..., index: _Optional[int] = ..., message: _Optional[_Union[ChannelMessage, _Mapping]] = ..., proposer: _Optional[str] = ..., receipt: _Optional[_Union[Receipt, _Mapping]] = ..., stream: _Optional[str] = ..., time: _Optional[int] = ..., tx_hashes: _Optional[_Iterable[str]] = ..., type: _Optional[str] = ...) -> None: ...

class GetAccountProofRequest(_message.Message):
    __slots__ = ("address", "asset")
    ADDRESS_FIELD_NUMBER: _ClassVar[int]
    ASSET_FIELD_NUMBER: _ClassVar[int]
    address: str
    asset: str
    def __init__(self, address: _Optional[str] = ..., asset: _Optional[str] = ...) -> None: ...

class GetAccountRequest(_message.Message):
    __slots__ = ("address",)
    ADDRESS_FIELD_NUMBER: _ClassVar[int]
    address: str
    def __init__(self, address: _Optional[str] = ...) -> None: ...

class GetAllowanceRequest(_message.Message):
    __slots__ = ("asset", "owner", "spender")
    ASSET_FIELD_NUMBER: _ClassVar[int]
    OWNER_FIELD_NUMBER: _ClassVar[int]
    SPENDER_FIELD_NUMBER: _ClassVar[int]
    asset: str
    owner: str
    spender: str
    def __init__(self, asset: _Optional[str] = ..., owner: _Optional[str] = ..., spender: _Optional[str] = ...) -> None: ...

class GetAllowanceResponse(_message.Message):
    __slots__ = ("asset", "expires_at", "owner", "remaining", "spender")
    ASSET_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_AT_FIELD_NUMBER: _ClassVar[int]
    OWNER_FIELD_NUMBER: _ClassVar[int]
    REMAINING_FIELD_NUMBER: _ClassVar[int]
    SPENDER_FIELD_NUMBER: _ClassVar[int]
    asset: str
    expires_at: int
    owner: str
    remaining: int
    spender: str
    def __init__(self, asset: _Optional[str] = ..., expires_at: _Optional[int] = ..., owner: _Optional[str] = ..., remaining: _Optional[int] = ..., spender: _Optional[str] = ...) -> None: ...

class GetAssetRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class GetBlockRequest(_message.Message):
    __slots__ = ("height",)
    HEIGHT_FIELD_NUMBER: _ClassVar[int]
    height: int
    def __init__(self, height: _Optional[int] = ...) -> None: ...

class GetChannelGroupRequest(_message.Message):
    __slots__ = ("channel",)
    CHANNEL_FIELD_NUMBER: _ClassVar[int]
    channel: str
    def __init__(self, channel: _Optional[str] = ...) -> None: ...

class GetEscrowRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class GetGovernanceParamsRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class GetHealthRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class GetIntentRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class GetProofRequest(_message.Message):
    __slots__ = ("path",)
    PATH_FIELD_NUMBER: _ClassVar[int]
    path: str
    def __init__(self, path: _Optional[str] = ...) -> None: ...

class GetProposalRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class GetShieldedCircuitRequest(_message.Message):
    __slots__ = ("version",)
    VERSION_FIELD_NUMBER: _ClassVar[int]
    version: int
    def __init__(self, version: _Optional[int] = ...) -> None: ...

class GetShieldedCircuitResponse(_message.Message):
    __slots__ = ("circuit",)
    CIRCUIT_FIELD_NUMBER: _ClassVar[int]
    circuit: Circuit
    def __init__(self, circuit: _Optional[_Union[Circuit, _Mapping]] = ...) -> None: ...

class GetShieldedNoteRequest(_message.Message):
    __slots__ = ("commitment",)
    COMMITMENT_FIELD_NUMBER: _ClassVar[int]
    commitment: str
    def __init__(self, commitment: _Optional[str] = ...) -> None: ...

class GetShieldedNoteResponse(_message.Message):
    __slots__ = ("asset", "commitment", "cv", "d", "enc", "nullifier_base", "owner", "spent")
    ASSET_FIELD_NUMBER: _ClassVar[int]
    COMMITMENT_FIELD_NUMBER: _ClassVar[int]
    CV_FIELD_NUMBER: _ClassVar[int]
    D_FIELD_NUMBER: _ClassVar[int]
    ENC_FIELD_NUMBER: _ClassVar[int]
    NULLIFIER_BASE_FIELD_NUMBER: _ClassVar[int]
    OWNER_FIELD_NUMBER: _ClassVar[int]
    SPENT_FIELD_NUMBER: _ClassVar[int]
    asset: str
    commitment: str
    cv: str
    d: str
    enc: str
    nullifier_base: str
    owner: str
    spent: bool
    def __init__(self, asset: _Optional[str] = ..., commitment: _Optional[str] = ..., cv: _Optional[str] = ..., d: _Optional[str] = ..., enc: _Optional[str] = ..., nullifier_base: _Optional[str] = ..., owner: _Optional[str] = ..., spent: _Optional[bool] = ...) -> None: ...

class GetShieldedPolicyRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class GetShieldedPolicyResponse(_message.Message):
    __slots__ = ("active", "policy")
    ACTIVE_FIELD_NUMBER: _ClassVar[int]
    POLICY_FIELD_NUMBER: _ClassVar[int]
    active: int
    policy: _struct_pb2.Struct
    def __init__(self, active: _Optional[int] = ..., policy: _Optional[_Union[_struct_pb2.Struct, _Mapping]] = ...) -> None: ...

class GetStakingAccountRequest(_message.Message):
    __slots__ = ("address",)
    ADDRESS_FIELD_NUMBER: _ClassVar[int]
    address: str
    def __init__(self, address: _Optional[str] = ...) -> None: ...

class GetStatusRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class GetSubscriptionRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class GetSupplyRequest(_message.Message):
    __slots__ = ("asset",)
    ASSET_FIELD_NUMBER: _ClassVar[int]
    asset: str
    def __init__(self, asset: _Optional[str] = ...) -> None: ...

class GetSupplyResponse(_message.Message):
    __slots__ = ("asset", "burned", "supply")
    ASSET_FIELD_NUMBER: _ClassVar[int]
    BURNED_FIELD_NUMBER: _ClassVar[int]
    SUPPLY_FIELD_NUMBER: _ClassVar[int]
    asset: str
    burned: int
    supply: int
    def __init__(self, asset: _Optional[str] = ..., burned: _Optional[int] = ..., supply: _Optional[int] = ...) -> None: ...

class GetTransactionRequest(_message.Message):
    __slots__ = ("hash",)
    HASH_FIELD_NUMBER: _ClassVar[int]
    hash: str
    def __init__(self, hash: _Optional[str] = ...) -> None: ...

class GetTransactionStatusRequest(_message.Message):
    __slots__ = ("hash",)
    HASH_FIELD_NUMBER: _ClassVar[int]
    hash: str
    def __init__(self, hash: _Optional[str] = ...) -> None: ...

class GetTransferRequest(_message.Message):
    __slots__ = ("hash",)
    HASH_FIELD_NUMBER: _ClassVar[int]
    hash: str
    def __init__(self, hash: _Optional[str] = ...) -> None: ...

class GetVersionRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class GetWebhookKeyRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class GetWebhookKeyResponse(_message.Message):
    __slots__ = ("algorithm", "public_key")
    ALGORITHM_FIELD_NUMBER: _ClassVar[int]
    PUBLIC_KEY_FIELD_NUMBER: _ClassVar[int]
    algorithm: str
    public_key: str
    def __init__(self, algorithm: _Optional[str] = ..., public_key: _Optional[str] = ...) -> None: ...

class GetWorkspaceRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class GovernanceParams(_message.Message):
    __slots__ = ("constitutional_threshold_bps", "constitutional_timelock", "deposit_period", "max_actions", "max_voter_bps", "min_deposit", "quorum_bps", "threshold_bps", "timelock", "voting_period")
    CONSTITUTIONAL_THRESHOLD_BPS_FIELD_NUMBER: _ClassVar[int]
    CONSTITUTIONAL_TIMELOCK_FIELD_NUMBER: _ClassVar[int]
    DEPOSIT_PERIOD_FIELD_NUMBER: _ClassVar[int]
    MAX_ACTIONS_FIELD_NUMBER: _ClassVar[int]
    MAX_VOTER_BPS_FIELD_NUMBER: _ClassVar[int]
    MIN_DEPOSIT_FIELD_NUMBER: _ClassVar[int]
    QUORUM_BPS_FIELD_NUMBER: _ClassVar[int]
    THRESHOLD_BPS_FIELD_NUMBER: _ClassVar[int]
    TIMELOCK_FIELD_NUMBER: _ClassVar[int]
    VOTING_PERIOD_FIELD_NUMBER: _ClassVar[int]
    constitutional_threshold_bps: int
    constitutional_timelock: int
    deposit_period: int
    max_actions: int
    max_voter_bps: int
    min_deposit: int
    quorum_bps: int
    threshold_bps: int
    timelock: int
    voting_period: int
    def __init__(self, constitutional_threshold_bps: _Optional[int] = ..., constitutional_timelock: _Optional[int] = ..., deposit_period: _Optional[int] = ..., max_actions: _Optional[int] = ..., max_voter_bps: _Optional[int] = ..., min_deposit: _Optional[int] = ..., quorum_bps: _Optional[int] = ..., threshold_bps: _Optional[int] = ..., timelock: _Optional[int] = ..., voting_period: _Optional[int] = ...) -> None: ...

class GrantRequest(_message.Message):
    __slots__ = ("assets", "auditor", "purpose", "until")
    ASSETS_FIELD_NUMBER: _ClassVar[int]
    AUDITOR_FIELD_NUMBER: _ClassVar[int]
    FROM_FIELD_NUMBER: _ClassVar[int]
    PURPOSE_FIELD_NUMBER: _ClassVar[int]
    UNTIL_FIELD_NUMBER: _ClassVar[int]
    assets: _containers.RepeatedScalarFieldContainer[str]
    auditor: str
    purpose: str
    until: int
    def __init__(self, assets: _Optional[_Iterable[str]] = ..., auditor: _Optional[str] = ..., purpose: _Optional[str] = ..., until: _Optional[int] = ..., **kwargs) -> None: ...

class Health(_message.Message):
    __slots__ = ("height", "status")
    HEIGHT_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    height: int
    status: str
    def __init__(self, height: _Optional[int] = ..., status: _Optional[str] = ...) -> None: ...

class Intent(_message.Message):
    __slots__ = ("amount", "asset", "created_at", "expires_at", "id", "memo", "paid_at", "payee", "payer", "reference", "status", "tx_hash")
    AMOUNT_FIELD_NUMBER: _ClassVar[int]
    ASSET_FIELD_NUMBER: _ClassVar[int]
    CREATED_AT_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_AT_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    MEMO_FIELD_NUMBER: _ClassVar[int]
    PAID_AT_FIELD_NUMBER: _ClassVar[int]
    PAYEE_FIELD_NUMBER: _ClassVar[int]
    PAYER_FIELD_NUMBER: _ClassVar[int]
    REFERENCE_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    TX_HASH_FIELD_NUMBER: _ClassVar[int]
    amount: int
    asset: str
    created_at: int
    expires_at: int
    id: str
    memo: str
    paid_at: int
    payee: str
    payer: str
    reference: str
    status: str
    tx_hash: str
    def __init__(self, amount: _Optional[int] = ..., asset: _Optional[str] = ..., created_at: _Optional[int] = ..., expires_at: _Optional[int] = ..., id: _Optional[str] = ..., memo: _Optional[str] = ..., paid_at: _Optional[int] = ..., payee: _Optional[str] = ..., payer: _Optional[str] = ..., reference: _Optional[str] = ..., status: _Optional[str] = ..., tx_hash: _Optional[str] = ...) -> None: ...

class ListAccountTransactionsRequest(_message.Message):
    __slots__ = ("address", "cursor", "limit")
    ADDRESS_FIELD_NUMBER: _ClassVar[int]
    CURSOR_FIELD_NUMBER: _ClassVar[int]
    LIMIT_FIELD_NUMBER: _ClassVar[int]
    address: str
    cursor: str
    limit: int
    def __init__(self, address: _Optional[str] = ..., cursor: _Optional[str] = ..., limit: _Optional[int] = ...) -> None: ...

class ListAssetsRequest(_message.Message):
    __slots__ = ("cursor", "issuer", "limit", "order")
    CLASS_FIELD_NUMBER: _ClassVar[int]
    CURSOR_FIELD_NUMBER: _ClassVar[int]
    ISSUER_FIELD_NUMBER: _ClassVar[int]
    LIMIT_FIELD_NUMBER: _ClassVar[int]
    ORDER_FIELD_NUMBER: _ClassVar[int]
    cursor: str
    issuer: str
    limit: int
    order: str
    def __init__(self, cursor: _Optional[str] = ..., issuer: _Optional[str] = ..., limit: _Optional[int] = ..., order: _Optional[str] = ..., **kwargs) -> None: ...

class ListAuditGrantLogRequest(_message.Message):
    __slots__ = ("after", "limit")
    AFTER_FIELD_NUMBER: _ClassVar[int]
    LIMIT_FIELD_NUMBER: _ClassVar[int]
    after: int
    limit: int
    def __init__(self, after: _Optional[int] = ..., limit: _Optional[int] = ...) -> None: ...

class ListAuditGrantsRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class ListBlocksRequest(_message.Message):
    __slots__ = ("cursor", "limit", "order", "proposer", "sort")
    CURSOR_FIELD_NUMBER: _ClassVar[int]
    LIMIT_FIELD_NUMBER: _ClassVar[int]
    ORDER_FIELD_NUMBER: _ClassVar[int]
    PROPOSER_FIELD_NUMBER: _ClassVar[int]
    SORT_FIELD_NUMBER: _ClassVar[int]
    cursor: str
    limit: int
    order: str
    proposer: str
    sort: str
    def __init__(self, cursor: _Optional[str] = ..., limit: _Optional[int] = ..., order: _Optional[str] = ..., proposer: _Optional[str] = ..., sort: _Optional[str] = ...) -> None: ...

class ListChannelMessagesRequest(_message.Message):
    __slots__ = ("after", "channel", "limit")
    AFTER_FIELD_NUMBER: _ClassVar[int]
    CHANNEL_FIELD_NUMBER: _ClassVar[int]
    LIMIT_FIELD_NUMBER: _ClassVar[int]
    after: int
    channel: str
    limit: int
    def __init__(self, after: _Optional[int] = ..., channel: _Optional[str] = ..., limit: _Optional[int] = ...) -> None: ...

class ListProposalsRequest(_message.Message):
    __slots__ = ("cursor", "limit", "order", "status")
    CURSOR_FIELD_NUMBER: _ClassVar[int]
    LIMIT_FIELD_NUMBER: _ClassVar[int]
    ORDER_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    cursor: str
    limit: int
    order: str
    status: str
    def __init__(self, cursor: _Optional[str] = ..., limit: _Optional[int] = ..., order: _Optional[str] = ..., status: _Optional[str] = ...) -> None: ...

class ListShieldedCircuitsRequest(_message.Message):
    __slots__ = ("height",)
    HEIGHT_FIELD_NUMBER: _ClassVar[int]
    height: int
    def __init__(self, height: _Optional[int] = ...) -> None: ...

class ListShieldedCircuitsResponse(_message.Message):
    __slots__ = ("circuit", "circuits")
    CIRCUIT_FIELD_NUMBER: _ClassVar[int]
    CIRCUITS_FIELD_NUMBER: _ClassVar[int]
    circuit: Circuit
    circuits: _containers.RepeatedCompositeFieldContainer[Circuit]
    def __init__(self, circuit: _Optional[_Union[Circuit, _Mapping]] = ..., circuits: _Optional[_Iterable[_Union[Circuit, _Mapping]]] = ...) -> None: ...

class ListShieldedNotesRequest(_message.Message):
    __slots__ = ("after", "limit", "owner")
    AFTER_FIELD_NUMBER: _ClassVar[int]
    LIMIT_FIELD_NUMBER: _ClassVar[int]
    OWNER_FIELD_NUMBER: _ClassVar[int]
    after: str
    limit: int
    owner: str
    def __init__(self, after: _Optional[str] = ..., limit: _Optional[int] = ..., owner: _Optional[str] = ...) -> None: ...

class ListShieldedNotesResponse(_message.Message):
    __slots__ = ("next_cursor", "notes")
    class Note(_message.Message):
        __slots__ = ("asset", "commitment", "cv", "d", "enc", "nullifier_base", "owner", "spent")
        ASSET_FIELD_NUMBER: _ClassVar[int]
        COMMITMENT_FIELD_NUMBER: _ClassVar[int]
        CV_FIELD_NUMBER: _ClassVar[int]
        D_FIELD_NUMBER: _ClassVar[int]
        ENC_FIELD_NUMBER: _ClassVar[int]
        NULLIFIER_BASE_FIELD_NUMBER: _ClassVar[int]
        OWNER_FIELD_NUMBER: _ClassVar[int]
        SPENT_FIELD_NUMBER: _ClassVar[int]
        asset: str
        commitment: str
        cv: str
        d: str
        enc: str
        nullifier_base: str
        owner: str
        spent: bool
        def __init__(self, asset: _Optional[str] = ..., commitment: _Optional[str] = ..., cv: _Optional[str] = ..., d: _Optional[str] = ..., enc: _Optional[str] = ..., nullifier_base: _Optional[str] = ..., owner: _Optional[str] = ..., spent: _Optional[bool] = ...) -> None: ...
    NEXT_CURSOR_FIELD_NUMBER: _ClassVar[int]
    NOTES_FIELD_NUMBER: _ClassVar[int]
    next_cursor: str
    notes: _containers.RepeatedCompositeFieldContainer[ListShieldedNotesResponse.Note]
    def __init__(self, next_cursor: _Optional[str] = ..., notes: _Optional[_Iterable[_Union[ListShieldedNotesResponse.Note, _Mapping]]] = ...) -> None: ...

class ListShieldedReservesRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class ListShieldedReservesResponse(_message.Message):
    __slots__ = ("reserves",)
    class Reserve(_message.Message):
        __slots__ = ("amount", "asset")
        AMOUNT_FIELD_NUMBER: _ClassVar[int]
        ASSET_FIELD_NUMBER: _ClassVar[int]
        amount: int
        asset: str
        def __init__(self, amount: _Optional[int] = ..., asset: _Optional[str] = ...) -> None: ...
    RESERVES_FIELD_NUMBER: _ClassVar[int]
    reserves: _containers.RepeatedCompositeFieldContainer[ListShieldedReservesResponse.Reserve]
    def __init__(self, reserves: _Optional[_Iterable[_Union[ListShieldedReservesResponse.Reserve, _Mapping]]] = ...) -> None: ...

class ListValidatorsRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class ListWorkspaceAuditRequest(_message.Message):
    __slots__ = ("after", "limit")
    AFTER_FIELD_NUMBER: _ClassVar[int]
    LIMIT_FIELD_NUMBER: _ClassVar[int]
    after: int
    limit: int
    def __init__(self, after: _Optional[int] = ..., limit: _Optional[int] = ...) -> None: ...

class ListWorkspaceMembersRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class LogLevel(_message.Message):
    __slots__ = ("level",)
    LEVEL_FIELD_NUMBER: _ClassVar[int]
    level: str
    def __init__(self, level: _Optional[str] = ...) -> None: ...

class ProduceBlockRequest(_message.Message):
    __slots__ = ()
    def __init__(self) -> None: ...

class Proof(_message.Message):
    __slots__ = ("key", "siblings", "value", "depth", "included", "terminal", "leaf_path", "leaf_value")
    KEY_FIELD_NUMBER: _ClassVar[int]
    SIBLINGS_FIELD_NUMBER: _ClassVar[int]
    VALUE_FIELD_NUMBER: _ClassVar[int]
    DEPTH_FIELD_NUMBER: _ClassVar[int]
    INCLUDED_FIELD_NUMBER: _ClassVar[int]
    TERMINAL_FIELD_NUMBER: _ClassVar[int]
    LEAF_PATH_FIELD_NUMBER: _ClassVar[int]
    LEAF_VALUE_FIELD_NUMBER: _ClassVar[int]
    key: str
    siblings: _containers.RepeatedScalarFieldContainer[str]
    value: str
    depth: int
    included: bool
    terminal: str
    leaf_path: str
    leaf_value: str
    def __init__(self, key: _Optional[str] = ..., siblings: _Optional[_Iterable[str]] = ..., value: _Optional[str] = ..., depth: _Optional[int] = ..., included: _Optional[bool] = ..., terminal: _Optional[str] = ..., leaf_path: _Optional[str] = ..., leaf_value: _Optional[str] = ...) -> None: ...

class Proposal(_message.Message):
    __slots__ = ("abstain", "actions", "activation_height", "attributed", "created_at", "deposit", "execution_error", "id", "kind", "network", "no", "nonce", "proposer", "refunded", "status", "timelock_end", "title", "total_power", "votes", "voting_end", "voting_start", "yes")
    class AttributedEntry(_message.Message):
        __slots__ = ("key", "value")
        KEY_FIELD_NUMBER: _ClassVar[int]
        VALUE_FIELD_NUMBER: _ClassVar[int]
        key: str
        value: str
        def __init__(self, key: _Optional[str] = ..., value: _Optional[str] = ...) -> None: ...
    class VotesEntry(_message.Message):
        __slots__ = ("key", "value")
        KEY_FIELD_NUMBER: _ClassVar[int]
        VALUE_FIELD_NUMBER: _ClassVar[int]
        key: str
        value: ProposalVote
        def __init__(self, key: _Optional[str] = ..., value: _Optional[_Union[ProposalVote, _Mapping]] = ...) -> None: ...
    ABSTAIN_FIELD_NUMBER: _ClassVar[int]
    ACTIONS_FIELD_NUMBER: _ClassVar[int]
    ACTIVATION_HEIGHT_FIELD_NUMBER: _ClassVar[int]
    ATTRIBUTED_FIELD_NUMBER: _ClassVar[int]
    CREATED_AT_FIELD_NUMBER: _ClassVar[int]
    DEPOSIT_FIELD_NUMBER: _ClassVar[int]
    EXECUTION_ERROR_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    KIND_FIELD_NUMBER: _ClassVar[int]
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    NO_FIELD_NUMBER: _ClassVar[int]
    NONCE_FIELD_NUMBER: _ClassVar[int]
    PROPOSER_FIELD_NUMBER: _ClassVar[int]
    REFUNDED_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    TIMELOCK_END_FIELD_NUMBER: _ClassVar[int]
    TITLE_FIELD_NUMBER: _ClassVar[int]
    TOTAL_POWER_FIELD_NUMBER: _ClassVar[int]
    VOTES_FIELD_NUMBER: _ClassVar[int]
    VOTING_END_FIELD_NUMBER: _ClassVar[int]
    VOTING_START_FIELD_NUMBER: _ClassVar[int]
    YES_FIELD_NUMBER: _ClassVar[int]
    abstain: int
    actions: _containers.RepeatedCompositeFieldContainer[ProposalAction]
    activation_height: int
    attributed: _containers.ScalarMap[str, str]
    created_at: int
    deposit: int
    execution_error: str
    id: str
    kind: str
    network: str
    no: int
    nonce: int
    proposer: str
    refunded: bool
    status: str
    timelock_end: int
    title: str
    total_power: int
    votes: _containers.MessageMap[str, ProposalVote]
    voting_end: int
    voting_start: int
    yes: int
    def __init__(self, abstain: _Optional[int] = ..., actions: _Optional[_Iterable[_Union[ProposalAction, _Mapping]]] = ..., activation_height: _Optional[int] = ..., attributed: _Optional[_Mapping[str, str]] = ..., created_at: _Optional[int] = ..., deposit: _Optional[int] = ..., execution_error: _Optional[str] = ..., id: _Optional[str] = ..., kind: _Optional[str] = ..., network: _Optional[str] = ..., no: _Optional[int] = ..., nonce: _Optional[int] = ..., proposer: _Optional[str] = ..., refunded: _Optional[bool] = ..., status: _Optional[str] = ..., timelock_end: _Optional[int] = ..., title: _Optional[str] = ..., total_power: _Optional[int] = ..., votes: _Optional[_Mapping[str, ProposalVote]] = ..., voting_end: _Optional[int] = ..., voting_start: _Optional[int] = ..., yes: _Optional[int] = ...) -> None: ...

class ProposalAction(_message.Message):
    __slots__ = ("params", "type")
    PARAMS_FIELD_NUMBER: _ClassVar[int]
    TYPE_FIELD_NUMBER: _ClassVar[int]
    params: _struct_pb2.Struct
    type: str
    def __init__(self, params: _Optional[_Union[_struct_pb2.Struct, _Mapping]] = ..., type: _Optional[str] = ...) -> None: ...

class ProposalPage(_message.Message):
    __slots__ = ("cursor", "items")
    CURSOR_FIELD_NUMBER: _ClassVar[int]
    ITEMS_FIELD_NUMBER: _ClassVar[int]
    cursor: str
    items: _containers.RepeatedCompositeFieldContainer[Proposal]
    def __init__(self, cursor: _Optional[str] = ..., items: _Optional[_Iterable[_Union[Proposal, _Mapping]]] = ...) -> None: ...

class ProposalVote(_message.Message):
    __slots__ = ("at", "delegators", "option", "role", "weight")
    class DelegatorsEntry(_message.Message):
        __slots__ = ("key", "value")
        KEY_FIELD_NUMBER: _ClassVar[int]
        VALUE_FIELD_NUMBER: _ClassVar[int]
        key: str
        value: int
        def __init__(self, key: _Optional[str] = ..., value: _Optional[int] = ...) -> None: ...
    AT_FIELD_NUMBER: _ClassVar[int]
    DELEGATORS_FIELD_NUMBER: _ClassVar[int]
    OPTION_FIELD_NUMBER: _ClassVar[int]
    ROLE_FIELD_NUMBER: _ClassVar[int]
    WEIGHT_FIELD_NUMBER: _ClassVar[int]
    at: int
    delegators: _containers.ScalarMap[str, int]
    option: str
    role: str
    weight: int
    def __init__(self, at: _Optional[int] = ..., delegators: _Optional[_Mapping[str, int]] = ..., option: _Optional[str] = ..., role: _Optional[str] = ..., weight: _Optional[int] = ...) -> None: ...

class PublishChannelMessageRequest(_message.Message):
    __slots__ = ("body", "channel")
    BODY_FIELD_NUMBER: _ClassVar[int]
    CHANNEL_FIELD_NUMBER: _ClassVar[int]
    body: ChannelMessageRequest
    channel: str
    def __init__(self, body: _Optional[_Union[ChannelMessageRequest, _Mapping]] = ..., channel: _Optional[str] = ...) -> None: ...

class Receipt(_message.Message):
    __slots__ = ("code", "error", "events", "fee", "fee_asset", "hash", "height", "success")
    CODE_FIELD_NUMBER: _ClassVar[int]
    ERROR_FIELD_NUMBER: _ClassVar[int]
    EVENTS_FIELD_NUMBER: _ClassVar[int]
    FEE_FIELD_NUMBER: _ClassVar[int]
    FEE_ASSET_FIELD_NUMBER: _ClassVar[int]
    HASH_FIELD_NUMBER: _ClassVar[int]
    HEIGHT_FIELD_NUMBER: _ClassVar[int]
    SUCCESS_FIELD_NUMBER: _ClassVar[int]
    code: str
    error: str
    events: _containers.RepeatedCompositeFieldContainer[ReceiptEvent]
    fee: int
    fee_asset: str
    hash: str
    height: int
    success: bool
    def __init__(self, code: _Optional[str] = ..., error: _Optional[str] = ..., events: _Optional[_Iterable[_Union[ReceiptEvent, _Mapping]]] = ..., fee: _Optional[int] = ..., fee_asset: _Optional[str] = ..., hash: _Optional[str] = ..., height: _Optional[int] = ..., success: _Optional[bool] = ...) -> None: ...

class ReceiptEvent(_message.Message):
    __slots__ = ("attrs", "type")
    class AttrsEntry(_message.Message):
        __slots__ = ("key", "value")
        KEY_FIELD_NUMBER: _ClassVar[int]
        VALUE_FIELD_NUMBER: _ClassVar[int]
        key: str
        value: str
        def __init__(self, key: _Optional[str] = ..., value: _Optional[str] = ...) -> None: ...
    ATTRS_FIELD_NUMBER: _ClassVar[int]
    TYPE_FIELD_NUMBER: _ClassVar[int]
    attrs: _containers.ScalarMap[str, str]
    type: str
    def __init__(self, attrs: _Optional[_Mapping[str, str]] = ..., type: _Optional[str] = ...) -> None: ...

class RemoveWorkspaceMemberRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class RequestFaucetRequest(_message.Message):
    __slots__ = ("body",)
    class Body(_message.Message):
        __slots__ = ("address",)
        ADDRESS_FIELD_NUMBER: _ClassVar[int]
        address: str
        def __init__(self, address: _Optional[str] = ...) -> None: ...
    BODY_FIELD_NUMBER: _ClassVar[int]
    body: RequestFaucetRequest.Body
    def __init__(self, body: _Optional[_Union[RequestFaucetRequest.Body, _Mapping]] = ...) -> None: ...

class RequestFaucetResponse(_message.Message):
    __slots__ = ("hash",)
    HASH_FIELD_NUMBER: _ClassVar[int]
    hash: str
    def __init__(self, hash: _Optional[str] = ...) -> None: ...

class RevokeAuditGrantRequest(_message.Message):
    __slots__ = ("id",)
    ID_FIELD_NUMBER: _ClassVar[int]
    id: str
    def __init__(self, id: _Optional[str] = ...) -> None: ...

class SetLogLevelRequest(_message.Message):
    __slots__ = ("body",)
    BODY_FIELD_NUMBER: _ClassVar[int]
    body: LogLevel
    def __init__(self, body: _Optional[_Union[LogLevel, _Mapping]] = ...) -> None: ...

class SetWorkspaceMemberRequest(_message.Message):
    __slots__ = ("body", "id")
    class Body(_message.Message):
        __slots__ = ("role",)
        ROLE_FIELD_NUMBER: _ClassVar[int]
        role: str
        def __init__(self, role: _Optional[str] = ...) -> None: ...
    BODY_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    body: SetWorkspaceMemberRequest.Body
    id: str
    def __init__(self, body: _Optional[_Union[SetWorkspaceMemberRequest.Body, _Mapping]] = ..., id: _Optional[str] = ...) -> None: ...

class SimulateTransactionRequest(_message.Message):
    __slots__ = ("tx",)
    TX_FIELD_NUMBER: _ClassVar[int]
    tx: bytes
    def __init__(self, tx: _Optional[bytes] = ...) -> None: ...

class Stake(_message.Message):
    __slots__ = ("address", "delegation", "stake", "unbonding")
    class UnbondingItem(_message.Message):
        __slots__ = ("amount", "release")
        AMOUNT_FIELD_NUMBER: _ClassVar[int]
        RELEASE_FIELD_NUMBER: _ClassVar[int]
        amount: int
        release: int
        def __init__(self, amount: _Optional[int] = ..., release: _Optional[int] = ...) -> None: ...
    ADDRESS_FIELD_NUMBER: _ClassVar[int]
    DELEGATION_FIELD_NUMBER: _ClassVar[int]
    STAKE_FIELD_NUMBER: _ClassVar[int]
    UNBONDING_FIELD_NUMBER: _ClassVar[int]
    address: str
    delegation: str
    stake: int
    unbonding: _containers.RepeatedCompositeFieldContainer[Stake.UnbondingItem]
    def __init__(self, address: _Optional[str] = ..., delegation: _Optional[str] = ..., stake: _Optional[int] = ..., unbonding: _Optional[_Iterable[_Union[Stake.UnbondingItem, _Mapping]]] = ...) -> None: ...

class Status(_message.Message):
    __slots__ = ("chain", "devnet", "halted", "height", "mempool", "network", "protocol_version", "state_root", "time", "signature_suites")
    CHAIN_FIELD_NUMBER: _ClassVar[int]
    DEVNET_FIELD_NUMBER: _ClassVar[int]
    HALTED_FIELD_NUMBER: _ClassVar[int]
    HEIGHT_FIELD_NUMBER: _ClassVar[int]
    MEMPOOL_FIELD_NUMBER: _ClassVar[int]
    NETWORK_FIELD_NUMBER: _ClassVar[int]
    PROTOCOL_VERSION_FIELD_NUMBER: _ClassVar[int]
    STATE_ROOT_FIELD_NUMBER: _ClassVar[int]
    TIME_FIELD_NUMBER: _ClassVar[int]
    SIGNATURE_SUITES_FIELD_NUMBER: _ClassVar[int]
    chain: str
    devnet: bool
    halted: str
    height: int
    mempool: int
    network: str
    protocol_version: str
    state_root: str
    time: int
    signature_suites: _containers.RepeatedScalarFieldContainer[str]
    def __init__(self, chain: _Optional[str] = ..., devnet: _Optional[bool] = ..., halted: _Optional[str] = ..., height: _Optional[int] = ..., mempool: _Optional[int] = ..., network: _Optional[str] = ..., protocol_version: _Optional[str] = ..., state_root: _Optional[str] = ..., time: _Optional[int] = ..., signature_suites: _Optional[_Iterable[str]] = ...) -> None: ...

class StreamEventsRequest(_message.Message):
    __slots__ = ("channel", "stream")
    CHANNEL_FIELD_NUMBER: _ClassVar[int]
    FROM_FIELD_NUMBER: _ClassVar[int]
    STREAM_FIELD_NUMBER: _ClassVar[int]
    channel: str
    stream: str
    def __init__(self, channel: _Optional[str] = ..., stream: _Optional[str] = ..., **kwargs) -> None: ...

class StreamEventsResponse(_message.Message):
    __slots__ = ("data", "event", "id")
    DATA_FIELD_NUMBER: _ClassVar[int]
    EVENT_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    data: EventData
    event: str
    id: str
    def __init__(self, data: _Optional[_Union[EventData, _Mapping]] = ..., event: _Optional[str] = ..., id: _Optional[str] = ...) -> None: ...

class SubmitResult(_message.Message):
    __slots__ = ("hash", "receipt", "status")
    HASH_FIELD_NUMBER: _ClassVar[int]
    RECEIPT_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    hash: str
    receipt: Receipt
    status: str
    def __init__(self, hash: _Optional[str] = ..., receipt: _Optional[_Union[Receipt, _Mapping]] = ..., status: _Optional[str] = ...) -> None: ...

class SubmitTransactionRequest(_message.Message):
    __slots__ = ("tx",)
    TX_FIELD_NUMBER: _ClassVar[int]
    tx: bytes
    def __init__(self, tx: _Optional[bytes] = ...) -> None: ...

class Subscription(_message.Message):
    __slots__ = ("amount_per_period", "asset", "cancelled_at", "charged_period", "charged_total", "created_at", "expires_at", "id", "payee", "payer", "period", "period_start", "status", "total_cap")
    AMOUNT_PER_PERIOD_FIELD_NUMBER: _ClassVar[int]
    ASSET_FIELD_NUMBER: _ClassVar[int]
    CANCELLED_AT_FIELD_NUMBER: _ClassVar[int]
    CHARGED_PERIOD_FIELD_NUMBER: _ClassVar[int]
    CHARGED_TOTAL_FIELD_NUMBER: _ClassVar[int]
    CREATED_AT_FIELD_NUMBER: _ClassVar[int]
    EXPIRES_AT_FIELD_NUMBER: _ClassVar[int]
    ID_FIELD_NUMBER: _ClassVar[int]
    PAYEE_FIELD_NUMBER: _ClassVar[int]
    PAYER_FIELD_NUMBER: _ClassVar[int]
    PERIOD_FIELD_NUMBER: _ClassVar[int]
    PERIOD_START_FIELD_NUMBER: _ClassVar[int]
    STATUS_FIELD_NUMBER: _ClassVar[int]
    TOTAL_CAP_FIELD_NUMBER: _ClassVar[int]
    amount_per_period: int
    asset: str
    cancelled_at: int
    charged_period: int
    charged_total: int
    created_at: int
    expires_at: int
    id: str
    payee: str
    payer: str
    period: int
    period_start: int
    status: str
    total_cap: int
    def __init__(self, amount_per_period: _Optional[int] = ..., asset: _Optional[str] = ..., cancelled_at: _Optional[int] = ..., charged_period: _Optional[int] = ..., charged_total: _Optional[int] = ..., created_at: _Optional[int] = ..., expires_at: _Optional[int] = ..., id: _Optional[str] = ..., payee: _Optional[str] = ..., payer: _Optional[str] = ..., period: _Optional[int] = ..., period_start: _Optional[int] = ..., status: _Optional[str] = ..., total_cap: _Optional[int] = ...) -> None: ...

class ThresholdVerifyRequest(_message.Message):
    __slots__ = ("bound", "commitments", "context", "direction", "proof")
    BOUND_FIELD_NUMBER: _ClassVar[int]
    COMMITMENTS_FIELD_NUMBER: _ClassVar[int]
    CONTEXT_FIELD_NUMBER: _ClassVar[int]
    DIRECTION_FIELD_NUMBER: _ClassVar[int]
    PROOF_FIELD_NUMBER: _ClassVar[int]
    bound: int
    commitments: _containers.RepeatedScalarFieldContainer[str]
    context: str
    direction: str
    proof: str
    def __init__(self, bound: _Optional[int] = ..., commitments: _Optional[_Iterable[str]] = ..., context: _Optional[str] = ..., direction: _Optional[str] = ..., proof: _Optional[str] = ...) -> None: ...

class ThresholdVerifyResult(_message.Message):
    __slots__ = ("asset", "bound", "context", "direction", "reason", "valid")
    ASSET_FIELD_NUMBER: _ClassVar[int]
    BOUND_FIELD_NUMBER: _ClassVar[int]
    CONTEXT_FIELD_NUMBER: _ClassVar[int]
    DIRECTION_FIELD_NUMBER: _ClassVar[int]
    REASON_FIELD_NUMBER: _ClassVar[int]
    VALID_FIELD_NUMBER: _ClassVar[int]
    asset: str
    bound: int
    context: str
    direction: str
    reason: str
    valid: bool
    def __init__(self, asset: _Optional[str] = ..., bound: _Optional[int] = ..., context: _Optional[str] = ..., direction: _Optional[str] = ..., reason: _Optional[str] = ..., valid: _Optional[bool] = ...) -> None: ...

class Transfer(_message.Message):
    __slots__ = ("amount", "asset", "hash", "refund_of", "refundable", "refunded", "to", "memo", "memo_enc")
    AMOUNT_FIELD_NUMBER: _ClassVar[int]
    ASSET_FIELD_NUMBER: _ClassVar[int]
    FROM_FIELD_NUMBER: _ClassVar[int]
    HASH_FIELD_NUMBER: _ClassVar[int]
    REFUND_OF_FIELD_NUMBER: _ClassVar[int]
    REFUNDABLE_FIELD_NUMBER: _ClassVar[int]
    REFUNDED_FIELD_NUMBER: _ClassVar[int]
    TO_FIELD_NUMBER: _ClassVar[int]
    MEMO_FIELD_NUMBER: _ClassVar[int]
    MEMO_ENC_FIELD_NUMBER: _ClassVar[int]
    amount: int
    asset: str
    hash: str
    refund_of: str
    refundable: int
    refunded: int
    to: str
    memo: str
    memo_enc: str
    def __init__(self, amount: _Optional[int] = ..., asset: _Optional[str] = ..., hash: _Optional[str] = ..., refund_of: _Optional[str] = ..., refundable: _Optional[int] = ..., refunded: _Optional[int] = ..., to: _Optional[str] = ..., memo: _Optional[str] = ..., memo_enc: _Optional[str] = ..., **kwargs) -> None: ...

class TxWrapper(_message.Message):
    __slots__ = ("tx",)
    TX_FIELD_NUMBER: _ClassVar[int]
    tx: str
    def __init__(self, tx: _Optional[str] = ...) -> None: ...

class Validator(_message.Message):
    __slots__ = ("address", "proposer_priority", "pub_key", "pub_key_type", "voting_power")
    ADDRESS_FIELD_NUMBER: _ClassVar[int]
    PROPOSER_PRIORITY_FIELD_NUMBER: _ClassVar[int]
    PUB_KEY_FIELD_NUMBER: _ClassVar[int]
    PUB_KEY_TYPE_FIELD_NUMBER: _ClassVar[int]
    VOTING_POWER_FIELD_NUMBER: _ClassVar[int]
    address: str
    proposer_priority: int
    pub_key: str
    pub_key_type: str
    voting_power: int
    def __init__(self, address: _Optional[str] = ..., proposer_priority: _Optional[int] = ..., pub_key: _Optional[str] = ..., pub_key_type: _Optional[str] = ..., voting_power: _Optional[int] = ...) -> None: ...

class ValidatorSet(_message.Message):
    __slots__ = ("height", "items", "total")
    HEIGHT_FIELD_NUMBER: _ClassVar[int]
    ITEMS_FIELD_NUMBER: _ClassVar[int]
    TOTAL_FIELD_NUMBER: _ClassVar[int]
    height: int
    items: _containers.RepeatedCompositeFieldContainer[Validator]
    total: int
    def __init__(self, height: _Optional[int] = ..., items: _Optional[_Iterable[_Union[Validator, _Mapping]]] = ..., total: _Optional[int] = ...) -> None: ...

class VerifyThresholdProofRequest(_message.Message):
    __slots__ = ("body",)
    BODY_FIELD_NUMBER: _ClassVar[int]
    body: ThresholdVerifyRequest
    def __init__(self, body: _Optional[_Union[ThresholdVerifyRequest, _Mapping]] = ...) -> None: ...

class Version(_message.Message):
    __slots__ = ("api", "cbor", "protocol", "state", "tx_version")
    API_FIELD_NUMBER: _ClassVar[int]
    CBOR_FIELD_NUMBER: _ClassVar[int]
    PROTOCOL_FIELD_NUMBER: _ClassVar[int]
    STATE_FIELD_NUMBER: _ClassVar[int]
    TX_VERSION_FIELD_NUMBER: _ClassVar[int]
    api: str
    cbor: str
    protocol: str
    state: str
    tx_version: int
    def __init__(self, api: _Optional[str] = ..., cbor: _Optional[str] = ..., protocol: _Optional[str] = ..., state: _Optional[str] = ..., tx_version: _Optional[int] = ...) -> None: ...

class WorkspaceAuditEntry(_message.Message):
    __slots__ = ("action", "actor", "detail", "result", "seq", "target", "time")
    ACTION_FIELD_NUMBER: _ClassVar[int]
    ACTOR_FIELD_NUMBER: _ClassVar[int]
    DETAIL_FIELD_NUMBER: _ClassVar[int]
    RESULT_FIELD_NUMBER: _ClassVar[int]
    SEQ_FIELD_NUMBER: _ClassVar[int]
    TARGET_FIELD_NUMBER: _ClassVar[int]
    TIME_FIELD_NUMBER: _ClassVar[int]
    action: str
    actor: str
    detail: str
    result: str
    seq: int
    target: str
    time: int
    def __init__(self, action: _Optional[str] = ..., actor: _Optional[str] = ..., detail: _Optional[str] = ..., result: _Optional[str] = ..., seq: _Optional[int] = ..., target: _Optional[str] = ..., time: _Optional[int] = ...) -> None: ...

class WorkspaceAuditPage(_message.Message):
    __slots__ = ("items",)
    ITEMS_FIELD_NUMBER: _ClassVar[int]
    items: _containers.RepeatedCompositeFieldContainer[WorkspaceAuditEntry]
    def __init__(self, items: _Optional[_Iterable[_Union[WorkspaceAuditEntry, _Mapping]]] = ...) -> None: ...

class WorkspaceMember(_message.Message):
    __slots__ = ("id", "role")
    ID_FIELD_NUMBER: _ClassVar[int]
    ROLE_FIELD_NUMBER: _ClassVar[int]
    id: str
    role: str
    def __init__(self, id: _Optional[str] = ..., role: _Optional[str] = ...) -> None: ...

class WorkspaceMemberPage(_message.Message):
    __slots__ = ("items",)
    ITEMS_FIELD_NUMBER: _ClassVar[int]
    items: _containers.RepeatedCompositeFieldContainer[WorkspaceMember]
    def __init__(self, items: _Optional[_Iterable[_Union[WorkspaceMember, _Mapping]]] = ...) -> None: ...

class WorkspaceSelf(_message.Message):
    __slots__ = ("actor", "permissions", "role")
    ACTOR_FIELD_NUMBER: _ClassVar[int]
    PERMISSIONS_FIELD_NUMBER: _ClassVar[int]
    ROLE_FIELD_NUMBER: _ClassVar[int]
    actor: str
    permissions: _containers.RepeatedScalarFieldContainer[str]
    role: str
    def __init__(self, actor: _Optional[str] = ..., permissions: _Optional[_Iterable[str]] = ..., role: _Optional[str] = ...) -> None: ...
