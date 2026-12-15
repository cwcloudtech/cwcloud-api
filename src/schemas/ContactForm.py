from typing import Optional
from pydantic import BaseModel, UUID4

class ContactFormSchema(BaseModel):
    name: str
    mail_from: str
    mail_to: str
    copyright_name: Optional[str] = ""
    logo_url: Optional[str] = ""
    trusted_ips: Optional[str] = ""

class AdminContactFormSchema(ContactFormSchema):
    #? the owner's id: a number (the UI sends it as a JSON number, "12" is accepted too)
    user_id: int
    #? also open a support ticket for each request (admins only, off by default)
    support_ticket: Optional[bool] = False

class AdminContactFormUpdateSchema(ContactFormSchema):
    #? the new owner, when it changes
    user_id: Optional[int] = None
    #? switches the support ticket on or off; unchanged when absent
    support_ticket: Optional[bool] = None

class ContactFormRequestSchema(BaseModel):
    id: UUID4
    email: str
    subject: str
    message: str
    firstname: Optional[str] = ""
    name: Optional[str] = ""
    phone: Optional[str] = ""
