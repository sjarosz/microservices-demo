#!/usr/bin/python
#
# Copyright 2018 Google LLC
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#      http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

import random
from locust import FastHttpUser, TaskSet, between
from faker import Faker
fake = Faker()

funds = [
    'CIGEQ',
    'CIUSL',
    'CIEMG',
    'CIDIV',
    'CIGBL',
    'CIUST',
    'CIBAL',
    'CIT45',
    'CIINF',
    'CIREA',
    'CICLM',
    'CIMMF']

def index(l):
    l.client.get("/")

def setCurrency(l):
    currencies = ['EUR', 'USD', 'JPY', 'CAD', 'GBP', 'TRY']
    l.client.post("/setCurrency",
        {'currency_code': random.choice(currencies)})

def browseFund(l):
    l.client.get("/fund/" + random.choice(funds))

def viewProposal(l):
    l.client.get("/proposal")

def addToProposal(l):
    fund = random.choice(funds)
    l.client.get("/fund/" + fund)
    l.client.post("/proposal", {
        'fund_id': fund,
        'shares': random.randint(1, 500)})
    
def empty_proposal(l):
    l.client.post('/proposal/empty')

def invest(l):
    addToProposal(l)
    l.client.post("/proposal/invest", {
        'email': fake.email(),
        'street_address': fake.street_address(),
        'zip_code': fake.zipcode(),
        'city': fake.city(),
        'state': fake.state_abbr(),
        'country': fake.country(),
        'account_holder': fake.name(),
        'routing_number': '110000000',
        'account_number': str(random.randint(10**9, 10**12)),
        'account_type': random.choice(['checking', 'savings']),
        'risk_acknowledged': 'yes',
    })

def logout(l):
    l.client.get('/logout')  


class UserBehavior(TaskSet):

    def on_start(self):
        index(self)

    tasks = {index: 1,
        setCurrency: 2,
        browseFund: 10,
        addToProposal: 2,
        viewProposal: 3,
        invest: 1}

class WebsiteUser(FastHttpUser):
    tasks = [UserBehavior]
    wait_time = between(1, 10)
