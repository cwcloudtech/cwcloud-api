from typing import Literal, Optional

from pydantic import BaseModel, Field


class IpBanActionSchema(BaseModel):
    action: Literal['ban', 'unban']
    reason: Optional[str] = Field(default = None, max_length = 500)
